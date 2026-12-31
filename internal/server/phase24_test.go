package server

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/lsp"
)

func TestPhase24Providers(t *testing.T) {
	s, call, _ := phase23(t)
	const uri = "file:///Format.php"
	const src = "<?php\nif($ok){\n$v=1+2;\n    }\n"
	s.docs.Open(uri, 1, src)
	p := map[string]any{"textDocument": lsp.TextDocumentIdentifier{URI: uri}, "options": map[string]any{"insertSpaces": true, "tabSize": 2}}
	for _, method := range []string{"formatting", "rangeFormatting", "onTypeFormatting"} {
		p["range"] = lsp.Range{Start: lsp.Position{Line: 2}, End: lsp.Position{Line: 3}}
		p["position"] = lsp.Position{Line: 2, Character: 7}
		p["ch"] = ";"
		raw := call("textDocument/"+method, p)
		var res struct{ Result []lsp.TextEdit }
		if err := json.Unmarshal([]byte(strings.SplitN(raw, "\r\n\r\n", 2)[1]), &res); err != nil || len(res.Result) == 0 {
			t.Errorf("%s: %s", method, raw)
			continue
		}
		for _, e := range res.Result {
			if method != "formatting" && (e.Range.Start.Line != 2 || e.Range.End.Line != 2) {
				t.Errorf("%s outside line: %+v", method, e)
			}
		}
	}
}
