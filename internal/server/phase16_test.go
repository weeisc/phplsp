package server

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/weeisc/phplsp/internal/lsp"
)

func TestPhase16QuickFixUsesIndex(t *testing.T) {
	var output bytes.Buffer
	s, err := New(nil, &output, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	s.initialized = true
	close(s.ready)
	uri := "file:///Sample.php"
	s.docs.Open(uri, 1, "<?php\ninterface Task { function run(); }\nclass Sample implements Task {}")
	s.docs.WithDocument(uri, s.idx.UpdateDocument)
	s.handleMessage(lsp.IncomingMessage{ID: json.RawMessage("1"), Method: "textDocument/codeAction", Params: json.RawMessage(`{"textDocument":{"uri":"file:///Sample.php"},"range":{"start":{"line":2,"character":7},"end":{"line":2,"character":7}},"context":{"only":["quickfix"],"diagnostics":[]}}`)})
	s.work.Wait()
	if !bytes.Contains(output.Bytes(), []byte("Implement missing methods")) {
		t.Fatal(output.String())
	}
}
