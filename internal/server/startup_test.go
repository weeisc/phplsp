package server

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weeisc/phplsp/internal/analysis"
	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestLocalEditsBeforeIndexReady(t *testing.T) {
	const src = "<?php\nuse App\\Unused;\nfunction work($arg) { $value = $arg; return $value; }"
	for _, tc := range []struct{ method, params, want string }{
		{"prepareRename", `"position":{"line":2,"character":25}`, `"placeholder":"value"`},
		{"rename", `"position":{"line":2,"character":25},"newName":"total"`, `"newText":"total"`},
		{"codeAction", `"context":{"only":["source.organizeImports"]}`, "source.organizeImports"},
		{"codeAction", `"context":{"only":["source.fixAll"]}`, "source.fixAll.phplsp"},
		{"codeAction", `"range":{"start":{"line":1,"character":0},"end":{"line":1,"character":0}},"context":{"only":["quickfix"]}`, "Remove unused import Unused"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			var out bytes.Buffer
			s, err := New(nil, &out, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer s.stop()
			s.initialized = true
			s.docs.Open("file:///Local.php", 1, src)
			s.docs.WithDocument("file:///Local.php", s.idx.UpdateDocument)
			s.handleMessage(lsp.IncomingMessage{Method: "textDocument/" + tc.method, ID: json.RawMessage("1"), Params: json.RawMessage(`{"textDocument":{"uri":"file:///Local.php"},` + tc.params + `}`)})
			done := make(chan struct{})
			go func() { s.work.Wait(); close(done) }()
			select {
			case <-done:
				if !strings.Contains(out.String(), tc.want) {
					t.Fatal(out.String())
				}
			case <-time.After(time.Second):
				t.Fatal("local edit waited for the workspace")
			}
		})
	}
}

func TestRefreshOpenDocumentsAfterScan(t *testing.T) {
	var out bytes.Buffer
	s, err := New(nil, &out, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	s.cfg.RootPath = t.TempDir()
	s.idx = index.New(s.cfg, document.EncodingUTF16)
	t.Setenv("LOCALAPPDATA", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if err := os.WriteFile(filepath.Join(s.cfg.RootPath, "Base.php"), []byte("<?php class Base {}"), 0600); err != nil {
		t.Fatal(err)
	}
	uri := config.PathToURI(filepath.Join(s.cfg.RootPath, "Child.php"))
	s.docs.Open(uri, 7, "<?php class Child extends Base { #[\\Override] function oops() {} }")
	s.syncIndexAndDiagnostics(uri)
	if strings.Contains(out.String(), "php-override-missing") {
		t.Fatal(out.String())
	}
	out.Reset()
	rev := s.edits.Load()
	s.startIndex()
	s.work.Wait()
	if !strings.Contains(out.String(), "php-override-missing") || !strings.Contains(out.String(), `"version":7`) || rev != s.edits.Load() {
		t.Fatalf("diagnostics did not refresh independently: %s", out.String())
	}
}

func TestDependenciesOfChangedBuffers(t *testing.T) {
	s, err := New(nil, &bytes.Buffer{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	poll := s.openDependencies()
	uri := "file:///Demo.php"
	src := `<?php
namespace App;
use Lib\{ParentType as ParentAlias, Task, Extra};
use function Lib\helper;
class Service extends ParentAlias implements Task {
    use LocalTrait;
    public function load(Input $p): Result { return new \Lib\Result(); }
}
namespace Other;
use P\OtherClass;
`
	s.docs.Open(uri, 1, src)
	s.syncIndexAndDiagnostics(uri)
	names := poll()
	for _, expected := range []string{"Lib\\ParentType", "Lib\\Task", "Lib\\Extra", "App\\LocalTrait", "App\\Input", "App\\Result", "Lib\\Result", "P\\OtherClass"} {
		if !slices.Contains(names, expected) {
			t.Errorf("missing %s in %v", expected, names)
		}
	}
	if slices.Contains(names, "Lib\\helper") || len(poll()) != 0 {
		t.Fatal("unexpected or duplicate dependencies")
	}
	s.docs.Change(uri, 2, []lsp.TextDocumentContentChangeEvent{{Text: "<?php new Fresh();"}})
	s.syncIndexAndDiagnostics(uri)
	if got := poll(); !slices.Equal(got, []string{"Fresh"}) {
		t.Fatal(got)
	}
}

func TestRenameStartupBoundaries(t *testing.T) {
	s, err := New(nil, &bytes.Buffer{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	const uri = "file:///Scope.php"
	const src = `<?php class X {
        public static $field;
        public function __construct(public $promoted) { echo $promoted; }
        public function work($arg) { $value=1; $fn=fn() => $arg+$value; echo self::$field; }
    }`
	s.docs.Open(uri, 1, src)
	s.docs.WithDocument(uri, func(v document.View) {
		for _, marker := range []string{"$field", "$promoted", "echo $promoted", "$arg", "=> $arg", "self::$field", "function work", "$value", "+$value"} {
			pos := v.Lines.PositionFromOffset(strings.Index(src, marker)+len(marker)-1, v.Encoding)
			if analysis.IsLocalRename(v, pos) != strings.HasSuffix(marker, "$value") {
				t.Errorf("misclassified %s", marker)
			}
		}
	})
}

func TestBackgroundDiagnosticsIgnoreStaleSnapshot(t *testing.T) {
	var out bytes.Buffer
	s, err := New(nil, &out, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	const uri = "file:///Reopened.php"
	s.docs.Open(uri, 1, "<?php class Old {}")
	old, release := s.docs.Snapshot(uri)
	defer release()
	payload := s.diagnostics(old)
	s.docs.Change(uri, 2, []lsp.TextDocumentContentChangeEvent{{Text: "<?php class Newer {}"}})
	s.publishDiagnostics(&old, payload)
	s.docs.Close(uri)
	s.publishDiagnostics(&old, payload)
	s.docs.Open(uri, 1, "<?php class Reopened {}")
	s.publishDiagnostics(&old, payload)
	if out.Len() != 0 {
		t.Fatal("published obsolete diagnostics", out.String())
	}
}

func TestFlowDiagnosticsDuringEdits(t *testing.T) {
	var out bytes.Buffer
	s, err := New(nil, &out, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	const uri = "file:///Flow.php"
	const bad = "<?php class Flow {function go(){ $this->missing(); echo $unknown; }}"
	s.docs.Open(uri, 1, bad)
	s.syncIndexAndDiagnostics(uri)
	if !strings.Contains(out.String(), "php-undefined-variable") || strings.Contains(out.String(), "php-undefined-method") {
		t.Fatal(out.String())
	}
	close(s.ready)
	out.Reset()
	s.refreshDiagnostics()
	if !strings.Contains(out.String(), "php-undefined-method") {
		t.Fatal(out.String())
	}
	out.Reset()
	change := func(version int, text string) {
		raw, err := json.Marshal(map[string]any{"textDocument": map[string]any{"uri": uri, "version": version}, "contentChanges": []map[string]string{{"text": text}}})
		if err != nil {
			t.Fatal(err)
		}
		s.onDidChange(lsp.IncomingMessage{Params: raw})
	}
	change(2, bad+" ")
	change(3, "<?php class Fixed {}")
	if s.idx.FindType("Fixed") == nil {
		t.Error("delayed index update")
	}
	s.work.Wait()
	if strings.Count(out.String(), "textDocument/publishDiagnostics") != 1 || !strings.Contains(out.String(), `"version":3`) || !strings.Contains(out.String(), `"diagnostics":[]`) {
		t.Fatal(out.String())
	}
	out.Reset()
	change(4, bad)
	s.onDidClose(lsp.IncomingMessage{Params: json.RawMessage(`{"textDocument":{"uri":"file:///Flow.php"}}`)})
	s.work.Wait()
	if strings.Contains(out.String(), "php-undefined") || strings.Count(out.String(), "textDocument/publishDiagnostics") != 1 {
		t.Fatal(out.String())
	}
}
