package analysis

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
)

func TestVendorImplementationOnDemand(t *testing.T) {
	cfg := config.Default()
	cfg.RootPath = t.TempDir()
	dir := filepath.Join(cfg.RootPath, "vendor", "example", "transport", "src")
	write := func(rel, src string) string {
		path := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
		return config.PathToURI(path)
	}
	const src = `<?php namespace Demo; abstract class Writer { abstract public function write($data); }`
	uri := write("IO/Writer.php", src)
	write("IO/Socket.php", `<?php namespace Demo; class Socket extends Writer {function write($data){}}`)
	write("IO/Bridge.php", `<?php namespace Demo; abstract class Bridge extends Writer {}`)
	stream := write("Adapters/Stream.php", `<?php namespace Demo; class Stream extends Bridge {function write($data){}}`)
	write("IO/Other.php", `<?php namespace Demo; class Other {function write($data){}}`)
	write("../../another/External.php", `<?php namespace Demo; class External extends Writer {function write($data){}}`)
	mgr, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.CloseAll()
	mgr.Open(uri, 1, src)
	idx := index.New(cfg, document.EncodingUTF16)
	ctx := context.Background()
	mgr.WithDocument(uri, func(v document.View) {
		idx.IndexWorkspace()
		idx.UpdateDocument(v)
		pos := v.Lines.PositionFromOffset(strings.Index(src, "write(")+1, v.Encoding)
		before := len(idx.AllTypes())
		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		if len(Implementations(canceled, v, idx, pos)) != 0 || len(idx.AllTypes()) != before {
			t.Fatal("unexpected eager vendor loading")
		}
		got := Implementations(ctx, v, idx, pos)
		if len(got) != 2 || got[0].URI != stream || !strings.HasSuffix(got[1].URI, "Socket.php") {
			t.Fatalf("implementations %+v", got)
		}
	})
	mgr.Open(stream, 2, `<?php namespace Demo; class Stream {function write($data){}}`)
	mgr.WithDocument(stream, func(edited document.View) { idx.UpdateDocument(edited) })
	mgr.WithDocument(uri, func(v document.View) {
		pos := v.Lines.PositionFromOffset(strings.Index(src, "write(")+1, v.Encoding)
		if got := Implementations(ctx, v, idx, pos); len(got) != 1 {
			t.Errorf("overwrote an open buffer: %+v", got)
		}
		fresh := index.New(cfg, document.EncodingUTF16)
		fresh.UpdateDocument(v)
		sub := TypeHierarchy(ctx, fresh, hierarchyItem(&fresh.FindType("Demo\\Writer").Symbol), true)
		if len(sub) != 2 {
			t.Errorf("expected direct subtypes, got %+v", sub)
		}
	})
}
