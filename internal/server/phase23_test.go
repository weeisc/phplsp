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

func phase23(t *testing.T) (*Server, func(string, any) string, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "composer.json"), []byte(`{"autoload":{"psr-4":{"App\\":"src/"}}}`), 0644); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	s, err := New(nil, &out, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.stop)
	call := func(method string, p any) string {
		out.Reset()
		data, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		s.handleMessage(lsp.IncomingMessage{ID: json.RawMessage("2"), Method: method, Params: data})
		s.work.Wait()
		return out.String()
	}
	resp := call("initialize", map[string]any{"rootUri": config.PathToURI(root), "capabilities": json.RawMessage(`{"textDocument":{"diagnostic":{},"semanticTokens":{"requests":{"full":{"delta":true}}}}}`), "initializationOptions": map[string]bool{"indexProgress": true}})
	for _, k := range []string{"declarationProvider", "typeDefinitionProvider", "foldingRangeProvider", "selectionRangeProvider", "diagnosticProvider", "willRename", "didRename", `"delta":true`} {
		if !strings.Contains(resp, k) {
			t.Error("missing", k)
		}
	}
	call("initialized", map[string]any{})
	return s, call, root
}
func TestPhase23Editor(t *testing.T) {
	s, call, root := phase23(t)
	uri := config.PathToURI(filepath.Join(root, "src", "UseIt.php"))
	src := `<?php
namespace App;
interface Job {function work(): Result;}
class Result {}
class Runner implements Job {
 public function work(): Result {
  return new Result;
 }
}
$r = new Runner;
$r->work();
`
	s.docs.Open(uri, 1, src)
	s.docs.WithDocument(uri, s.idx.UpdateDocument)
	p := map[string]any{"textDocument": map[string]string{"uri": uri}, "position": lsp.Position{Line: 10, Character: 5}, "positions": []lsp.Position{{Line: 10, Character: 5}, {Line: 6, Character: 10}}}
	for method, expect := range map[string]string{"declaration": `"line":2`, "typeDefinition": `"line":3`, "selectionRange": `"parent":`, "foldingRange": `"startLine":5`} {
		if got := call("textDocument/"+method, p); !strings.Contains(got, expect) {
			t.Errorf("%s %s", method, got)
		}
	}
	read := func(method string) map[string]any {
		var msg struct{ Result map[string]any }
		raw := call("textDocument/"+method, p)
		if err := json.Unmarshal([]byte(strings.SplitN(raw, "\r\n\r\n", 2)[1]), &msg); err != nil || msg.Result["resultId"] == nil {
			t.Fatalf("%s: %s", method, raw)
		}
		p["previousResultId"] = msg.Result["resultId"]
		return msg.Result
	}
	full := read("semanticTokens/full")
	if len(full["data"].([]any)) < 30 {
		t.Error("missing PHP tokens")
	}
	if d := read("semanticTokens/full/delta"); len(d["edits"].([]any)) != 0 {
		t.Error(d)
	}
	s.docs.Open(uri, 2, src+"// TODO")
	if d := read("semanticTokens/full/delta"); len(d["edits"].([]any)) != 1 {
		t.Error(d)
	}
	p["previousResultId"] = "stale"
	if full := read("semanticTokens/full/delta"); full["data"] == nil {
		t.Error("no fallback")
	}
	s.docs.Open(uri, 3, src+"$x = ;")
	if d := read("diagnostic"); d["kind"] != "full" || len(d["items"].([]any)) == 0 {
		t.Error(d)
	}
	if d := read("diagnostic"); d["kind"] != "unchanged" || d["items"] != nil {
		t.Error(d)
	}
	s.docs.Open(uri, 4, src)
	if d := read("diagnostic"); d["kind"] != "full" || len(d["items"].([]any)) != 0 {
		t.Error(d)
	}
}
func TestPhase23Move(t *testing.T) {
	s, call, root := phase23(t)
	uri := func(rel string) string { return config.PathToURI(filepath.Join(root, "src", rel)) }
	open := func(path, src string) {
		u := uri(path)
		s.docs.Open(u, 1, src)
		s.docs.WithDocument(u, s.idx.UpdateDocument)
	}
	open("Data/User.php", `<?php namespace App\Data; class User extends Base {function cloneMe(): User {return new User;}}`)
	open("Data/Base.php", `<?php namespace App\Data; class Base {}`)
	open("Client.php", `<?php namespace App; use App\Data\User; class Client {function run(User $a){return new \App\Data\User;}}`)
	open("Other.php", `<?php namespace App; use App\Data\{User as Item, Base}; function f(Item $a){echo 'User';}`)
	move := func(from, to string) string {
		return call("workspace/willRenameFiles", map[string]any{"files": []map[string]string{{"oldUri": uri(from), "newUri": uri(to)}}})
	}
	got := move("Data/User.php", "Domain/Person.php")
	for _, part := range []string{`App\\Domain`, `App\\Domain\\Person`, `\\App\\Data\\Base`, `"newText":"Person"`, "Other.php", "Client.php"} {
		if !strings.Contains(got, part) {
			t.Errorf("missing %s: %s", part, got)
			break
		}
	}
	if got := move("Data", "Moved"); !strings.Contains(got, `App\\Moved`) || !strings.Contains(got, "Base.php") {
		t.Error(got)
	}
	if got := move("Data/User.php", "Data/Base.php"); strings.Contains(got, "newText") {
		t.Error("collision", got)
	}
	if got := move("Data/User.php", "../../Outside.php"); strings.Contains(got, "newText") {
		t.Error("escaped root", got)
	}
}

func TestPhase23PullWorkspace(t *testing.T) {
	s, call, root := phase23(t)
	uri := config.PathToURI(filepath.Join(root, "Broken.php"))
	s.publishDiagnostics(nil, lsp.PublishDiagnosticsParams{URI: uri, Diagnostics: []lsp.Diagnostic{{Message: "broken"}}})
	type item struct {
		Kind, URI, ResultID string
		Items               *[]lsp.Diagnostic
	}
	read := func(id string) item {
		params := map[string]any{}
		if id != "" {
			params["previousResultIds"] = []priorDiagnostic{{URI: uri, Value: id}}
		}
		raw := call("workspace/diagnostic", params)
		var resp struct{ Result struct{ Items []item } }
		if err := json.Unmarshal([]byte(strings.SplitN(raw, "\r\n\r\n", 2)[1]), &resp); err != nil || len(resp.Result.Items) != 1 {
			t.Fatal(raw)
		}
		return resp.Result.Items[0]
	}
	first := read("")
	if first.Kind != "full" || first.URI != uri || first.Items == nil || len(*first.Items) != 1 {
		t.Fatal(first)
	}
	if same := read(first.ResultID); same.Kind != "unchanged" || same.Items != nil {
		t.Error(same)
	}
	s.publishDiagnostics(nil, lsp.PublishDiagnosticsParams{URI: uri})
	if fixed := read(first.ResultID); fixed.Kind != "full" || fixed.Items == nil || len(*fixed.Items) != 0 {
		t.Error(fixed)
	}
}
