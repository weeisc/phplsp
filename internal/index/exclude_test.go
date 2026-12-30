package index

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
)

func TestPhase15Exclude(t *testing.T) {
	root := t.TempDir()
	paths := map[string]string{"app/Ok.php": "Ok", "app/.scratch/Copy.php": "Copy", "app/Generated/Skip.php": "Skip", "app/Nested/Legacy.gen.php": "Legacy", "app/GeneratedExtra/Valid.php": "Valid"}
	for name, class := range paths {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("<?php class "+class+" {}"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	cache := t.TempDir()
	for _, tc := range []struct {
		opts  string
		count int
	}{
		{`{}`, 4}, {`{"indexExclude":["**/.scratch/**","app/Generated/**","app/**/*.gen.php"]}`, 2}, {`{"indexExclude":[]}`, 5},
	} {
		cfg := config.Load(config.PathToURI(root), []byte(tc.opts))
		cfg.PSR4[""] = []string{filepath.Join(root, "app/.scratch")}
		idx := New(cfg, document.EncodingUTF16)
		stats := idx.IndexWorkspaceContext(context.Background(), cache)
		if stats.Files != tc.count {
			t.Errorf("%s indexed %d instead of %d", tc.opts, stats.Files, tc.count)
		}
		for p, c := range paths {
			uri := config.PathToURI(filepath.Join(root, p))
			want := tc.count == 5 || c == "Ok" || c == "Valid" || tc.count == 4 && c != "Copy"
			idx.RefreshWatchedFile(uri, false)
			idx.ReloadFile(uri)
			if (idx.FindType(c) != nil) != want || idx.DiagnosticFile(uri) != want {
				t.Errorf("%s %s want %t", tc.opts, c, want)
			}
		}
	}
}
