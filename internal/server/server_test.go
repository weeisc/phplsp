package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"testing"
)

func writeMsg(w io.Writer, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "Content-Length: %d\r\n\r\n%s", len(b), b)
	return err
}

func TestServerEndToEndStdioFlow(t *testing.T) {
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	srv, err := New(inR, outW, nil)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	exitCh := make(chan int, 1)
	go func() {
		exitCh <- srv.Run()
		_ = outW.Close()
	}()

	// 1. initialize
	if err := writeMsg(inW, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"capabilities": map[string]any{},
		},
	}); err != nil {
		t.Fatal(err)
	}

	resp, err := readRaw(outR)
	if err != nil {
		t.Fatalf("read initialize response: %v", err)
	}
	if !bytes.Contains(resp, []byte(`"documentSymbolProvider":true`)) {
		t.Fatalf("unexpected initialize response: %s", resp)
	}

	// 2. initialized
	_ = writeMsg(inW, map[string]any{
		"jsonrpc": "2.0",
		"method":  "initialized",
		"params":  map[string]any{},
	})

	// 3. didOpen valid PHP file -> expect empty diagnostics notification
	uri := "file:///Z:/example/demo.php"
	_ = writeMsg(inW, map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didOpen",
		"params": map[string]any{
			"textDocument": map[string]any{
				"uri":        uri,
				"languageId": "php",
				"version":    1,
				"text":       "<?php\nclass Hello {\n    public function greet(): void {}\n}\n",
			},
		},
	})
	diagResp, err := readRaw(outR)
	if err != nil {
		t.Fatalf("read didOpen diagnostics: %v", err)
	}
	if !bytes.Contains(diagResp, []byte(`"diagnostics":[]`)) {
		t.Fatalf("expected empty diagnostics, got %s", diagResp)
	}

	// 4. documentSymbol request (with different Windows drive letter casing!)
	_ = writeMsg(inW, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "textDocument/documentSymbol",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": "file:///z:/example/demo.php"},
		},
	})
	symResp, err := readRaw(outR)
	if err != nil {
		t.Fatalf("read documentSymbol response: %v", err)
	}
	if !bytes.Contains(symResp, []byte(`"name":"Hello"`)) || !bytes.Contains(symResp, []byte(`"name":"greet"`)) {
		t.Fatalf("unexpected documentSymbol response: %s", symResp)
	}

	// 5. didChange introducing syntax error -> expect non-empty diagnostics
	_ = writeMsg(inW, map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didChange",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri, "version": 2},
			"contentChanges": []map[string]any{
				{
					"range": map[string]any{
						"start": map[string]any{"line": 2, "character": 31},
						"end":   map[string]any{"line": 2, "character": 31},
					},
					"text": " $broken->",
				},
			},
		},
	})
	errDiagResp, err := readRaw(outR)
	if err != nil {
		t.Fatalf("read error diagnostics: %v", err)
	}
	if bytes.Contains(errDiagResp, []byte(`"diagnostics":[]`)) {
		t.Fatalf("expected syntax diagnostic after bad edit, got %s", errDiagResp)
	}

	// 6. didClose -> clears diagnostics
	_ = writeMsg(inW, map[string]any{
		"jsonrpc": "2.0",
		"method":  "textDocument/didClose",
		"params": map[string]any{
			"textDocument": map[string]any{"uri": uri},
		},
	})
	closeDiagResp, err := readRaw(outR)
	if err != nil {
		t.Fatalf("read didClose diagnostics: %v", err)
	}
	if !bytes.Contains(closeDiagResp, []byte(`"diagnostics":[]`)) {
		t.Fatalf("expected cleared diagnostics on close, got %s", closeDiagResp)
	}

	// 7. shutdown + exit
	_ = writeMsg(inW, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "shutdown",
	})
	shutResp, err := readRaw(outR)
	if err != nil {
		t.Fatalf("read shutdown response: %v", err)
	}
	if !bytes.Contains(shutResp, []byte(`"result":null`)) {
		t.Fatalf("expected null result on shutdown, got %s", shutResp)
	}

	_ = writeMsg(inW, map[string]any{
		"jsonrpc": "2.0",
		"method":  "exit",
	})
	_ = inW.Close()

	if code := <-exitCh; code != 0 {
		t.Fatalf("server exit code = %d, want 0", code)
	}
}

func readRaw(r io.Reader) ([]byte, error) {
	var header bytes.Buffer
	buf := make([]byte, 1)
	for {
		if _, err := r.Read(buf); err != nil {
			return nil, err
		}
		header.WriteByte(buf[0])
		if bytes.HasSuffix(header.Bytes(), []byte("\r\n\r\n")) {
			break
		}
	}
	var length int
	if _, err := fmt.Sscanf(header.String(), "Content-Length: %d", &length); err != nil {
		return nil, fmt.Errorf("bad header %q: %w", header.String(), err)
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	return body, nil
}
