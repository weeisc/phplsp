package server

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestPhase13Workspace(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	t.Setenv("LOCALAPPDATA", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	put := func(name, src string) string {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
		return config.PathToURI(p)
	}
	const bad = "<?php class Api {}"
	const good = "<?php class Api {function run(){}}"
	api := put("Api.php", bad)
	caller := put("Caller.php", "<?php function callApi(Api $x){$x->run();}")
	for _, name := range []string{"vendor/L.php", "storage/framework/X.php", "template.blade.php", "node_modules/test.php"} {
		put(name, "<?php echo $missing;")
	}
	var out bytes.Buffer
	s, err := New(nil, &out, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	send := func(method string, p any) {
		raw, _ := json.Marshal(p)
		s.handleMessage(lsp.IncomingMessage{Method: method, Params: raw})
		s.work.Wait()
	}
	watch := func(uri string, kind int) {
		send("workspace/didChangeWatchedFiles", map[string]any{"changes": []any{map[string]any{"uri": uri, "type": kind}}})
	}
	check := func(uri, code string) {
		t.Helper()
		got := out.String()
		out.Reset()
		if !strings.Contains(got, uri) || !strings.Contains(got, code) || strings.Contains(got, "$missing") {
			t.Fatalf("want %s %s, got %s", uri, code, got)
		}
	}
	send("initialize", map[string]any{"rootUri": config.PathToURI(root)})
	check(caller, "php-undefined-method")
	put("Api.php", good)
	watch(api, 2)
	check(caller, `"diagnostics":[]`)
	watch(api, 2)
	if out.Len() != 0 {
		t.Fatalf("redundant clean notification %s", out.String())
	}
	send("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": api, "version": 2, "text": good}})
	out.Reset()
	send("textDocument/didChange", map[string]any{"textDocument": map[string]any{"uri": api, "version": 3}, "contentChanges": []any{map[string]any{"text": bad}}})
	check(caller, "php-undefined-method")
	send("textDocument/didClose", map[string]any{"textDocument": map[string]string{"uri": api}})
	check(caller, `"diagnostics":[]`)
	added := put("Added.php", "<?php function added(){echo $unknown;}")
	watch(added, 1)
	check(added, "php-undefined-variable")
	send("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": added, "version": 1, "text": "<?php function added(){}"}})
	check(added, `"diagnostics":[]`)
	send("textDocument/didClose", map[string]any{"textDocument": map[string]string{"uri": added}})
	check(added, "php-undefined-variable")
	if err := os.Remove(filepath.Join(root, "Added.php")); err != nil {
		t.Fatal(err)
	}
	watch(added, 3)
	check(added, `"diagnostics":[]`)

	reader := put("Reader.php", "<?php class Bag {} function readBag(Bag $b){echo $b->items;}")
	watch(reader, 1)
	check(reader, "php-undefined-property")
	base := put("Base.php", "<?php class Base {protected Bag $bag;}")
	watch(base, 1)
	writer := put("Writer.php", "<?php class Writer extends Base {function run(){ $this->bag->items=[]; }}")
	watch(writer, 1)
	check(reader, `"diagnostics":[]`)
	put("Base.php", "<?php class Base {protected Api $bag;}")
	watch(base, 2)
	check(reader, "php-undefined-property")
}

func TestPhase13Cache(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	t.Setenv("LOCALAPPDATA", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	file := filepath.Join(root, "Demo.php")
	write := func(src string) {
		if err := os.WriteFile(file, []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(version string, enabled bool) string {
		var out bytes.Buffer
		s, err := New(nil, &out, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer s.stop()
		raw, _ := json.Marshal(map[string]any{"rootUri": config.PathToURI(root), "initializationOptions": map[string]any{"indexProgress": true, "phpVersion": version, "workspaceDiagnostics": enabled}})
		s.handleMessage(lsp.IncomingMessage{Method: "initialize", Params: raw})
		s.handleMessage(lsp.IncomingMessage{Method: "initialized"})
		s.work.Wait()
		return out.String()
	}
	write("<?php function run(string $s=null){}")
	if got := run("8.4", false); strings.Contains(got, "publishDiagnostics") || strings.Contains(got, "diagnosticProgress") {
		t.Error(got)
	}
	if got := run("8.4", true); !strings.Contains(got, "php-deprecated") || strings.Contains(got, `"cached":true`) {
		t.Error(got)
	}
	if got := run("8.4", true); !strings.Contains(got, "php-deprecated") || !strings.Contains(got, `"cached":true`) {
		t.Error(got)
	}
	if got := run("8.1", true); strings.Contains(got, "php-deprecated") || strings.Contains(got, `"cached":true`) {
		t.Error(got)
	}
	if got := run("8.1", true); !strings.Contains(got, `"cached":true`) {
		t.Error("clean cache missed")
	}
	write("<?php function run(){echo $changed;}")
	if got := run("8.1", true); !strings.Contains(got, "php-undefined-variable") || strings.Contains(got, `"cached":true`) {
		t.Error(got)
	}
}

func TestPhase13StartupBuffer(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	t.Setenv("LOCALAPPDATA", cache)
	t.Setenv("XDG_CACHE_HOME", cache)
	api := filepath.Join(root, "Base.php")
	const src = "<?php class ServiceBase{}"
	files := map[string]string{api: src, filepath.Join(root, "Child.php"): "<?php class Child extends ServiceBase{}", filepath.Join(root, "Consumer.php"): "<?php function consumer(Child $c){ $c->run(); }"}
	for path, text := range files {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(live string, hit, warning bool) {
		t.Helper()
		var out bytes.Buffer
		s, err := New(nil, &out, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer s.stop()
		send := func(method string, p any) {
			data, _ := json.Marshal(p)
			s.handleMessage(lsp.IncomingMessage{Method: method, Params: data})
		}
		send("initialize", map[string]any{"rootUri": config.PathToURI(root), "initializationOptions": map[string]any{"indexProgress": true}})
		send("textDocument/didOpen", map[string]any{"textDocument": map[string]any{"uri": config.PathToURI(api), "version": 1, "text": live}})
		send("initialized", nil)
		s.work.Wait()
		if strings.Contains(out.String(), `"cached":true`) != hit || strings.Contains(out.String(), "php-undefined-method") != warning {
			t.Errorf("hit=%t warning=%t got %s", hit, warning, out.String())
		}
		if hit {
			out.Reset()
			send("textDocument/didChange", map[string]any{"textDocument": map[string]any{"uri": config.PathToURI(api), "version": 2}, "contentChanges": []any{map[string]any{"text": "<?php class ServiceBase{function run(){}}"}}})
			s.work.Wait()
			if !strings.Contains(out.String(), "Consumer.php") || strings.Contains(out.String(), "php-undefined-method") {
				t.Errorf("indirect dependency %s", out.String())
			}
		}
	}
	run(src, false, true)
	run(src, true, true)
	run("<?php class ServiceBase {function run(){}}", false, false)
}
