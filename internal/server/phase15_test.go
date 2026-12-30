package server

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/weeisc/phplsp/internal/lsp"
)

func TestPhase15Providers(t *testing.T) {
	var out bytes.Buffer
	s, err := New(nil, &out, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	send := func(method, params string) string {
		out.Reset()
		s.handleMessage(lsp.IncomingMessage{ID: json.RawMessage("1"), Method: method, Params: json.RawMessage(params)})
		s.work.Wait()
		return out.String()
	}
	got := send("initialize", `{"initializationOptions":{"indexProgress":true}}`)
	for _, key := range []string{"codeLensProvider", "callHierarchyProvider", "typeHierarchyProvider", "semanticTokensProvider"} {
		if !bytes.Contains([]byte(got), []byte(key)) {
			t.Errorf("missing %s", key)
		}
	}
	close(s.ready)
	const uri = "file:///Editor.php"
	s.docs.Open(uri, 1, "<?php\nclass Demo { function run(){} }\n// TODO\n")
	s.docs.WithDocument(uri, s.idx.UpdateDocument)
	for _, tc := range []struct {
		method, want string
		char         int
	}{
		{"textDocument/codeLens", `"data":{`, 6},
		{"textDocument/prepareCallHierarchy", `"name":"run"`, 23},
		{"textDocument/prepareTypeHierarchy", `"name":"Demo"`, 7},
		{"textDocument/semanticTokens/full", `"data":[2,3,4,`, 0},
	} {
		params, _ := json.Marshal(lsp.TextDocumentPositionParams{TextDocument: lsp.TextDocumentIdentifier{URI: uri}, Position: lsp.Position{Line: 1, Character: uint32(tc.char)}})
		if result := send(tc.method, string(params)); !bytes.Contains([]byte(result), []byte(tc.want)) {
			t.Errorf("%s: %s", tc.method, result)
		}
	}
}
