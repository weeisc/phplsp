package index

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
)

func TestScanPreservesLiveBuffer(t *testing.T) {
	cfg := config.Default()
	cfg.RootPath = t.TempDir()
	file := filepath.Join(cfg.RootPath, "User.php")
	if err := os.WriteFile(file, []byte("<?php class OnDisk {}"), 0600); err != nil {
		t.Fatal(err)
	}
	idx := New(cfg, document.EncodingUTF16)
	mgr, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.CloseAll()
	uri := config.PathToURI(file)
	mgr.Open(uri, 1, "<?php class LiveUser { function special() {} }")
	mgr.WithDocument(uri, idx.UpdateDocument)
	cacheDir := t.TempDir()
	idx.IndexWorkspaceContext(context.Background(), cacheDir)
	restored := New(cfg, document.EncodingUTF16)
	stats := restored.IndexWorkspaceContext(context.Background(), cacheDir)
	if stats.Hits != 1 || restored.FindType("OnDisk") == nil || restored.FindType("LiveUser") != nil {
		t.Fatal("cache must contain only the disk version")
	}
	if idx.FindType("LiveUser") == nil || idx.FindType("OnDisk") != nil {
		t.Fatal("scan overwrote unsaved changes")
	}
}

func TestCacheRefreshAndCandidates(t *testing.T) {
	cfg := config.Default()
	cfg.RootPath = t.TempDir()
	cache := t.TempDir()
	write := func(name, src string) string {
		path := filepath.Join(cfg.RootPath, name)
		if err := os.WriteFile(path, []byte("<?php "+src), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	scan := func(files, hits int) *Index {
		t.Helper()
		idx := New(cfg, document.EncodingUTF16)
		stats := idx.IndexWorkspaceContext(context.Background(), cache)
		if stats.Files != files || stats.Hits != hits || stats.CacheError != nil {
			t.Fatalf("scan = %+v want %d files, %d hits", stats, files, hits)
		}
		return idx
	}
	decl := write("C.php", "class C { public function Sample(): self {} }")
	caller := write("call.php", "function run(C $c) { $c->SAMPLE(); }")
	write("Other.php", "class Other { const EXAMPLE = 1; }")
	scan(3, 0)
	idx := scan(3, 3)
	method := idx.FindMethod("C", "sample")
	if method == nil || method.ObjectType != "self" || len(idx.ReferenceCandidates("sample")) != 2 {
		t.Fatal("missing cached method or reference candidates")
	}
	// Same size and timestamp: only the digest distinguishes these files.
	info, err := os.Stat(caller)
	if err != nil {
		t.Fatal(err)
	}
	write("call.php", "function run(C $c) { $c->SECOND(); }")
	if err := os.Chtimes(caller, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	idx.RefreshWatchedFile(config.PathToURI(caller), false)
	if len(idx.ReferenceCandidates("sample")) != 1 || len(idx.ReferenceCandidates("SECOND")) != 1 {
		t.Fatal("stale reference candidates after change")
	}
	idx = scan(3, 2)
	if len(idx.ReferenceCandidates("sample")) != 1 {
		t.Fatal("stale cache after same-size edit")
	}
	key := config.PathToURI(decl)
	rev, _ := idx.diskRevision(key)
	if err := os.Remove(decl); err != nil {
		t.Fatal(err)
	}
	idx.RefreshWatchedFile(key, true)
	if idx.publishDisk(key, rev, &fileSymbols{Names: []uint32{nameKey("sample")}}) || len(idx.ReferenceCandidates("Sample")) != 0 {
		t.Fatal("late scan resurrected deleted file")
	}
	idx = scan(2, 2)
	if idx.FindType("C") != nil {
		t.Fatal("cached deletion resurrected")
	}
	path := workspaceCachePath(cache, cfg.RootPath, document.EncodingUTF16)
	if err := os.WriteFile(path, []byte("invalid cache"), 0600); err != nil {
		t.Fatal(err)
	}
	scan(2, 0)
	scan(2, 2)
	if got := New(cfg, document.EncodingUTF8).IndexWorkspaceContext(context.Background(), cache); got.Hits != 0 {
		t.Error("reused incompatible position encoding")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := idx.IndexWorkspaceContext(ctx, cache); got.Files != 0 {
		t.Error("cancelled scan ran")
	}
	scan(2, 2)
}

func TestScanBatchesAndFilters(t *testing.T) {
	cfg := config.Default()
	cfg.RootPath = t.TempDir()
	for i := 0; i < 130; i++ {
		name := "Example" + strconv.Itoa(i)
		if err := os.WriteFile(filepath.Join(cfg.RootPath, name+".php"), []byte("<?php class "+name+" {}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cfg.RootPath, "large.php"), []byte("<?php class Large {}"+strings.Repeat(" ", 2*1024*1024)), 0600); err != nil {
		t.Fatal(err)
	}
	idx := New(cfg, document.EncodingUTF16)
	if n := idx.IndexWorkspace(); n != 130 || idx.FindType("Example129") == nil || idx.FindType("Large") != nil {
		t.Fatalf("unexpected scan result %d", n)
	}
}

func TestScanPrioritizesDependenciesBetweenBatches(t *testing.T) {
	cfg := config.Default()
	cfg.RootPath = t.TempDir()
	cfg.PSR4["App\\"] = []string{cfg.RootPath}
	cfg.Classmap["lib\\mapped"] = filepath.Join(cfg.RootPath, "ZMapped.php")
	for i := 0; i < 160; i++ {
		name := "A" + strconv.Itoa(i)
		if err := os.WriteFile(filepath.Join(cfg.RootPath, name+".php"), []byte("<?php class "+name+" {}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for name, src := range map[string]string{"ZTarget.php": "namespace App; class ZTarget {}", "ZMapped.php": "namespace Lib; class Mapped {}"} {
		if err := os.WriteFile(filepath.Join(cfg.RootPath, name), []byte("<?php "+src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	idx := New(cfg, document.EncodingUTF16)
	cache := t.TempDir()
	var previous int
	early := false
	progress := func(p ScanStats) {
		if p.Total != 162 || p.Processed < previous || p.Processed > 162 {
			t.Fatalf("bad progress %+v", p)
		}
		previous = p.Processed
		if p.Processed >= 66 && p.Processed < 162 {
			early = idx.hasFile(config.PathToURI(filepath.Join(cfg.RootPath, "ZTarget.php"))) && idx.hasFile(config.PathToURI(cfg.Classmap["lib\\mapped"]))
		}
	}
	deps := func() []string {
		if previous == 0 {
			return nil
		}
		return []string{"App\\ZTarget", "Lib\\Mapped", "App\\ZTarget", "App\\Missing"}
	}
	stats := idx.ScanWorkspace(context.Background(), cache, progress, deps)
	if !early || stats.Files != 162 || previous != 162 {
		t.Fatalf("priority=%v stats=%+v", early, stats)
	}
	if warm := New(cfg, document.EncodingUTF16).IndexWorkspaceContext(context.Background(), cache); warm.Hits != 162 {
		t.Fatal(warm)
	}
}

func TestPriorityWithoutComposerPreservesOrder(t *testing.T) {
	cfg := config.Default()
	cfg.RootPath = t.TempDir()
	write := func(name, src string) {
		if err := os.WriteFile(filepath.Join(cfg.RootPath, name+".php"), []byte("<?php "+src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 68; i++ {
		write("A"+strconv.Itoa(i), "class A"+strconv.Itoa(i)+" {}")
	}
	write("Y", "class Duplicate {function earlier(){}}")
	write("Z", "class Z {} class Duplicate {function later(){}}")
	idx := New(cfg, document.EncodingUTF16)
	early := false
	idx.ScanWorkspace(context.Background(), "", func(stats ScanStats) {
		if stats.Processed > 0 && stats.Processed < stats.Total && idx.FindType("Z") != nil {
			early = true
		}
	}, func() []string { return []string{"Z"} })
	if !early || idx.FindMethod("Duplicate", "later") == nil {
		t.Fatal("priority or declaration order lost")
	}
}

func TestLaravelRuntimeCopies(t *testing.T) {
	cfg := config.Default()
	cfg.RootPath = t.TempDir()
	write := func(rel, code string) string {
		p := filepath.Join(cfg.RootPath, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("<?php "+code), 0600); err != nil {
			t.Fatal(err)
		}
		return config.PathToURI(p)
	}
	live := write("app/Controller.php", "class Controller {public function run(){}}")
	duplicate := write("storage/framework/snapshot/app/Controller.php", "class Controller {}")
	write("app/storage/framework/Other.php", "class Other {}")
	logCopy := write("storage/logs/review/Controller.php", "class Controller {public function run():void{}}")
	write("app/storage/logs/Local.php", "class Local {}")
	idx := New(cfg, document.EncodingUTF16)
	idx.ScanWorkspace(context.Background(), t.TempDir(), nil, nil)
	idx.RefreshWatchedFile(duplicate, false)
	idx.RefreshWatchedFile(logCopy, false)
	idx.ReloadFile(logCopy)
	if idx.FindType("Local") == nil {
		t.Fatal("excluded nested application directory")
	}
	docs, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatal(err)
	}
	defer docs.CloseAll()
	docs.Open(logCopy, 1, "<?php class Controller {}")
	docs.WithDocument(logCopy, idx.UpdateDocument)
	if ts := idx.FindType("Controller"); ts == nil || ts.URI != live || idx.FindType("Other") == nil {
		t.Fatal("runtime copy shadows application controller")
	}
}
