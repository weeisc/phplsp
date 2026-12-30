package server

import (
	"bytes"
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/weeisc/phplsp/internal/lsp"
)

func TestPendingSearchDoesNotBlockHover(t *testing.T) {
	var out bytes.Buffer
	s, err := New(nil, &out, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	// Hold the index barrier closed to make the ordering deterministic.
	s.initialized = true
	const uri = "file:///Live.php"
	s.docs.Open(uri, 1, "<?php class Live { public function greet() {} }")
	s.docs.WithDocument(uri, s.idx.UpdateDocument)
	params := json.RawMessage(`{"textDocument":{"uri":"file:///Live.php"},"position":{"line":0,"character":37},"context":{"includeDeclaration":true}}`)
	s.handleMessage(lsp.IncomingMessage{ID: json.RawMessage("1"), Method: "workspace/symbol", Params: json.RawMessage(`{"query":"Live"}`)})
	s.handleMessage(lsp.IncomingMessage{ID: json.RawMessage(`"refs"`), Method: "textDocument/references", Params: params})
	s.handleMessage(lsp.IncomingMessage{ID: json.RawMessage("2"), Method: "textDocument/hover", Params: params})
	s.handleMessage(lsp.IncomingMessage{Method: "$/cancelRequest", Params: json.RawMessage(`{"id":"refs"}`)})
	close(s.ready)
	s.work.Wait()
	for i := 0; i < 3; i++ {
		data, err := readRaw(&out)
		if err != nil {
			t.Fatal(err)
		}
		var response lsp.ResponseMessage
		if err := json.Unmarshal(data, &response); err != nil {
			t.Fatal(err)
		}
		if i == 0 && string(response.ID) != "2" {
			t.Fatalf("hover was blocked: %s", data)
		}
		switch string(response.ID) {
		case "2":
			if !bytes.Contains(data, []byte("greet()")) {
				t.Fatalf("hover: %s", data)
			}
		case "1":
			if !bytes.Contains(data, []byte("Live.php")) {
				t.Fatalf("workspace: %s", data)
			}
		case `"refs"`:
			if response.Error == nil || response.Error.Code != lsp.CodeRequestCancelled {
				t.Fatalf("cancellation: %s", data)
			}
		default:
			t.Fatalf("unexpected response %s", data)
		}
	}
	if out.Len() != 0 || len(s.pending) != 0 {
		t.Fatal("duplicate response or leaked search")
	}
}

func TestCancelRunningSearchAndStop(t *testing.T) {
	var out bytes.Buffer
	s, err := New(nil, &out, nil)
	if err != nil {
		t.Fatal(err)
	}
	close(s.ready)
	started := make(chan struct{})
	released := make(chan struct{})
	s.query(json.RawMessage("7"), func() { close(released) }, func(ctx context.Context) any {
		close(started)
		<-ctx.Done()
		return "stale result"
	})
	<-started
	s.cancelRequest(json.RawMessage(`{"id":7}`))
	select {
	case <-released:
	case <-time.After(3 * time.Second):
		s.stop()
		t.Fatal("running query did not stop")
	}
	s.stop()
	if !bytes.Contains(out.Bytes(), []byte("-32800")) || bytes.Contains(out.Bytes(), []byte("stale result")) {
		t.Fatal(out.String())
	}
}

func TestConcurrentReferencesAndEdits(t *testing.T) {
	var out bytes.Buffer
	s, err := New(nil, &out, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	s.initialized = true
	close(s.ready)
	const uri = "file:///Live.php"
	const src = "<?php class Live { public function greet() {} } function check(Live $a) { $a->greet(); }"
	s.docs.Open(uri, 1, src)
	s.docs.WithDocument(uri, s.idx.UpdateDocument)
	const queries = 64
	for i := 1; i <= queries; i++ {
		id := json.RawMessage(strconv.Itoa(i))
		s.handleMessage(lsp.IncomingMessage{ID: id, Method: "textDocument/references", Params: json.RawMessage(`{"textDocument":{"uri":"file:///Live.php"},"position":{"line":0,"character":37},"context":{"includeDeclaration":true}}`)})
		if i%3 == 0 {
			s.cancelRequest(json.RawMessage(`{"id":` + string(id) + `}`))
		}
		s.docs.Change(uri, i+1, []lsp.TextDocumentContentChangeEvent{{Text: src + strings.Repeat(" ", i)}})
		s.docs.WithDocument(uri, s.idx.UpdateDocument)
	}
	s.work.Wait()
	seen := make(map[int]bool)
	for i := 0; i < queries; i++ {
		data, err := readRaw(&out)
		if err != nil {
			t.Fatal(err)
		}
		var r struct {
			ID     int
			Result []lsp.Location
			Error  *lsp.ResponseError
		}
		if err := json.Unmarshal(data, &r); err != nil {
			t.Fatal(err)
		}
		if seen[r.ID] || r.ID < 1 || r.ID > queries {
			t.Fatalf("duplicate or invalid id %d", r.ID)
		}
		seen[r.ID] = true
		if r.Error != nil {
			if r.ID%3 != 0 || r.Error.Code != lsp.CodeRequestCancelled {
				t.Fatalf("unexpected error %s", data)
			}
		} else if len(r.Result) != 2 {
			t.Fatalf("incomplete references %s", data)
		}
	}
	if out.Len() != 0 {
		t.Error("extra response")
	}
}
