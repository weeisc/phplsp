package server

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestWatchedFiles(t *testing.T) {
	dir := t.TempDir()
	s, err := New(nil, io.Discard, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	send := func(method string, params any) {
		data, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		s.handleMessage(lsp.IncomingMessage{Method: method, Params: data})
	}
	if err := os.WriteFile(filepath.Join(dir, "composer.json"), []byte(`{"autoload":{"psr-4":{"":"."}}}`), 0644); err != nil {
		t.Fatal(err)
	}
	send("initialize", map[string]string{"rootUri": config.PathToURI(dir)})
	<-s.ready
	file := filepath.Join(dir, "SecondModel.php")
	uri := config.PathToURI(file)
	write := func(path, name string) {
		if err := os.WriteFile(path, []byte("<?php class "+name+" {}"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	notify := func(uri string, kind int) {
		send("workspace/didChangeWatchedFiles", map[string]any{"changes": []any{map[string]any{"uri": uri, "type": kind}}})
	}
	write(file, "FirstModel")
	notify(uri, 1)
	if s.idx.FindType("FirstModel") == nil {
		t.Error("creation was ignored")
	}
	write(file, "SecondModel")
	notify(uri, 2)
	if s.idx.FindType("FirstModel") != nil || s.idx.FindType("SecondModel") == nil {
		t.Error("stale index after change")
	}
	s.docs.Open(uri, 1, "<?php class LiveModel {}")
	s.syncIndexAndDiagnostics(uri)
	notify(uri, 2)
	if s.idx.FindType("SecondModel") != nil || s.idx.FindType("LiveModel") == nil {
		t.Error("disk event replaced live changes")
	}
	send("textDocument/didClose", map[string]any{"textDocument": map[string]string{"uri": uri}})
	if s.idx.FindType("SecondModel") == nil {
		t.Error("closing did not restore disk version")
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	notify(uri, 3)
	if s.idx.FindType("SecondModel") != nil {
		t.Error("stale index after deletion")
	}
	for _, p := range []string{filepath.Join(dir, "vendor", "Lib.php"), filepath.Join(dir, "Example.txt"), filepath.Join(t.TempDir(), "Outside.php")} {
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		write(p, "Ignored")
		notify(config.PathToURI(p), 1)
		if s.idx.FindType("Ignored") != nil {
			t.Errorf("unexpected index entry for %s", p)
		}
	}
}
