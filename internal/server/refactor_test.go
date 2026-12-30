package server

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/weeisc/phplsp/internal/lsp"
)

func TestRenameRejectsStaleSnapshot(t *testing.T) {
	var out bytes.Buffer
	s, err := New(nil, &out, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	s.initialized = true
	const uri = "file:///Edit.php"
	s.docs.Open(uri, 1, "<?php class Example {}")
	s.docs.WithDocument(uri, s.idx.UpdateDocument)
	s.handleMessage(lsp.IncomingMessage{ID: json.RawMessage("1"), Method: "textDocument/rename", Params: json.RawMessage(`{"textDocument":{"uri":"file:///Edit.php"},"position":{"line":0,"character":14},"newName":"Model"}`)})
	s.handleMessage(lsp.IncomingMessage{Method: "textDocument/didChange", Params: json.RawMessage(`{"textDocument":{"uri":"file:///Edit.php","version":2},"contentChanges":[{"text":"<?php class Example { public $name; }"}]}`)})
	close(s.ready)
	s.work.Wait()
	if !bytes.Contains(out.Bytes(), []byte("-32801")) || bytes.Contains(out.Bytes(), []byte("newText")) {
		t.Fatal(out.String())
	}
}
