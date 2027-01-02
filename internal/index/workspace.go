package index

import (
	"bytes"
	"context"
	"crypto/sha256"
	"hash/crc32"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
	tree_sitter_php "github.com/tree-sitter/tree-sitter-php/bindings/go"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
)

// Compact fingerprints avoid retaining source words in the index. Collisions
// only add candidates, which are verified by semantic resolution.
func nameKey(s string) uint32 {
	return crc32.ChecksumIEEE([]byte(strings.ToLower(s)))
}

// Include names in comments and strings. False positives are cheap compared
// with missing a candidate, and tokenizing bytes avoids another CGO tree walk.
func identifierNames(src []byte) []uint32 {
	seen := make(map[uint32]struct{})
	var names []uint32
	for i := 0; i < len(src); {
		start := i
		for i < len(src) {
			if !identifierByte(src[i]) {
				break
			}
			i++
		}
		if start < i && !(src[start] >= '0' && src[start] <= '9') {
			name := nameKey(string(src[start:i]))
			if _, ok := seen[name]; !ok {
				seen[name] = struct{}{}
				names = append(names, name)
			}
		}
		i++
	}
	return names
}

// Laravel actions may be literal method names or implicit __invoke calls.
// Only widen the candidate set in files that mention a router. The lookup
// still verifies the receiver, argument slot and declaration.
func referenceNames(src []byte) ([]uint32, []uint32) {
	all := identifierNames(src)
	routes := slices.Contains(all, nameKey("route")) || slices.Contains(all, nameKey("router")) && bytes.Contains(src, []byte("$router"))
	if key := nameKey("__invoke"); routes && !slices.Contains(all, key) {
		all = append(all, key)
	}
	return all, memberNames(src, all, routes)
}

// Method declarations account for most hits on names like handle(). Keep
// only possible member uses for the cheap filter. A comment between an
// operator and a name falls back to the full identifier list for this file.
func memberNames(src []byte, all []uint32, routes bool) []uint32 {
	seen := make(map[uint32]bool)
	var names []uint32
	add := func(name string) {
		key := nameKey(name)
		if !seen[key] {
			seen[key] = true
			names = append(names, key)
		}
	}
	if routes {
		add("__invoke")
		for end, b := range src {
			if b != '\'' && b != '"' {
				continue
			}
			start := end
			for start > 0 && identifierByte(src[start-1]) {
				start--
			}
			if start < end && start > 0 && (src[start-1] == b || src[start-1] == '@') {
				add(string(src[start:end]))
			}
		}
	}
	for len(src) > 1 {
		i := bytes.IndexAny(src[1:], ":>")
		if i < 0 {
			break
		}
		op := string(src[i : i+2])
		src = src[i+1:]
		if op != "->" && op != "::" {
			continue
		}
		rest := bytes.TrimLeft(src[1:], " \t\r\n\v\f")
		if len(rest) > 0 && (rest[0] == '/' || rest[0] == '#') {
			return all
		}
		end := 0
		for end < len(rest) && identifierByte(rest[end]) {
			end++
		}
		if end > 0 {
			add(string(rest[:end]))
		}
	}
	return names
}

func identifierByte(b byte) bool {
	return b == '_' || b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b >= 128
}

func (idx *Index) diskRevision(key string) (uint64, bool) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	return idx.revisions[key], idx.files[key] != nil
}

// A disk read may race a document edit, close, watcher event, or lazy load.
// The version also tracks deletions so a late parse cannot resurrect a file.
func (idx *Index) publishDisk(key string, revision uint64, symbols *fileSymbols) bool {
	idx.mu.Lock()
	defer idx.mu.Unlock()
	if idx.revisions[key] != revision {
		return false
	}
	if current := idx.files[key]; current != nil && current.live {
		return false
	}
	idx.replaceLocked(key, symbols)
	return true
}

type ScanStats struct {
	Total, Processed int
	Files            int
	Hits             int
	CacheError       error
	URIs             []string
	Digest           [32]byte
}

func (idx *Index) IndexWorkspace() int {
	return idx.IndexWorkspaceContext(context.Background(), "").Files
}

type scanFile struct {
	path, uri string
	file      fs.DirEntry
	revision  uint64
	entry     cacheEntry
	hit       bool
	processed bool
}

func (idx *Index) IndexWorkspaceContext(ctx context.Context, cacheDir string) ScanStats {
	return idx.ScanWorkspace(ctx, cacheDir, nil, nil)
}

func scanKey(path string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

// Enumerate once for progress and to keep dependency lookups inside the
// filtered workspace. The scanner polls new dependencies between batches.
func (idx *Index) ScanWorkspace(ctx context.Context, cacheDir string, progress func(ScanStats), dependencies func() []string) ScanStats {
	var stats ScanStats
	root := idx.cfg.RootPath
	if root == "" || ctx.Err() != nil {
		return stats
	}
	var files []*scanFile
	byPath := make(map[string]*scanFile)
	byClass := make(map[string]*scanFile)
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return fs.SkipAll
		}
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if idx.skipDirectory(d.Name()) || idx.excludedPath(path) {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".env") || filepath.Ext(path) == ".json" && filepath.Base(filepath.Dir(path)) == "lang" {
			idx.refreshResource(path, false)
		}
		if strings.EqualFold(filepath.Ext(path), ".php") && !idx.excludedPath(path) {
			f := &scanFile{path: path, file: d}
			files = append(files, f)
			if dependencies != nil {
				byPath[scanKey(path)] = f
				// A unique basename is a scheduling hint for projects without
				// an autoloader. It never participates in symbol resolution.
				name := strings.ToLower(strings.TrimSuffix(d.Name(), filepath.Ext(d.Name())))
				if _, exists := byClass[name]; exists {
					byClass[name] = nil
				} else {
					byClass[name] = f
				}
			}
		}
		return nil
	})
	stats.Total = len(files)
	if ctx.Err() != nil {
		return stats
	}
	if progress != nil {
		progress(stats)
	}
	enc := idx.positionEncoding()
	cachePath := workspaceCachePath(cacheDir, root, enc)
	cached := loadCache(ctx, cachePath)
	next := make(map[string]cacheEntry, len(cached))
	jobs := make(chan *scanFile, 64)
	var batch sync.WaitGroup
	var workers sync.WaitGroup
	for range min(4, runtime.GOMAXPROCS(0)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			parser := tree_sitter.NewParser()
			defer parser.Close()
			err := parser.SetLanguage(tree_sitter.NewLanguage(tree_sitter_php.LanguagePHP()))
			for f := range jobs {
				if err == nil && ctx.Err() == nil {
					f.read(idx, parser, enc, cached[f.uri])
				}
				batch.Done()
			}
		}()
	}
	pending := make([]*scanFile, 0, 64)
	flush := func() {
		batch.Wait()
		for _, f := range pending {
			if ctx.Err() != nil {
				break
			}
			if f.processed {
				// Restore walk-order precedence for duplicate declarations.
				// A newer editor/watcher revision always wins.
				idx.mu.Lock()
				if f.entry.Symbols != nil && idx.files[f.uri] == f.entry.Symbols {
					idx.bindSymbolsLocked(f.entry.Symbols)
				}
				idx.mu.Unlock()
				continue
			}
			f.processed = true
			f.file = nil
			stats.Processed++
			if f.entry.Symbols == nil {
				continue
			}
			idx.publishDisk(f.uri, f.revision, f.entry.Symbols)
			stats.Files++
			if f.hit {
				stats.Hits++
			}
			if cachePath != "" {
				next[f.uri] = f.entry
			}
		}
		pending = pending[:0]
		if progress != nil && ctx.Err() == nil {
			progress(stats)
		}
	}
	enqueue := func(f *scanFile) {
		if !f.processed {
			f.uri = config.PathToURI(f.path)
			f.revision, _ = idx.diskRevision(f.uri)
			batch.Add(1)
			jobs <- f
		}
		pending = append(pending, f)
		if len(pending) == cap(pending) {
			flush()
		}
	}
	for start := 0; start < len(files) && ctx.Err() == nil; start += cap(pending) {
		if dependencies != nil {
			for _, name := range dependencies() {
				if ctx.Err() != nil {
					break
				}
				matched := idx.visitClassPaths(name, func(path string) bool {
					f := byPath[scanKey(path)]
					if f == nil {
						return false
					}
					if f.uri == "" {
						enqueue(f)
					}
					return true
				})
				if !matched {
					if f := byClass[strings.ToLower(shortName(name))]; f != nil && f.uri == "" {
						enqueue(f)
					}
				}
			}
			if len(pending) > 0 {
				flush()
			}
		}
		for _, f := range files[start:min(start+cap(pending), len(files))] {
			if ctx.Err() != nil {
				break
			}
			enqueue(f)
		}
		if len(pending) > 0 {
			flush()
		}
	}
	close(jobs)
	workers.Wait()
	if idx.cfg.WorkspaceDiagnostics && ctx.Err() == nil {
		h := sha256.New()
		for _, f := range files {
			if f.entry.Symbols == nil {
				continue
			}
			h.Write([]byte(f.uri))
			h.Write(f.entry.Digest[:])
			if idx.DiagnosticFile(f.uri) {
				stats.URIs = append(stats.URIs, f.uri)
			}
		}
		h.Sum(stats.Digest[:0])
	}
	if cachePath != "" && ctx.Err() == nil && (stats.Hits != stats.Files || len(cached) != stats.Files) {
		stats.CacheError = saveCache(ctx, cachePath, next)
	}
	return stats
}

func (f *scanFile) read(idx *Index, parser *tree_sitter.Parser, enc document.Encoding, old cacheEntry) {
	if info, err := f.file.Info(); err != nil || info.Size() > 2*1024*1024 {
		return
	}
	src, err := os.ReadFile(f.path)
	if err != nil {
		return
	}
	f.entry.Digest = sha256.Sum256(src)
	if old.Symbols != nil && f.entry.Digest == old.Digest {
		f.entry = old
		f.entry.Symbols.digest = f.entry.Digest
		f.hit = true
		return
	}
	tree := parser.Parse(src, nil)
	if tree == nil {
		return
	}
	defer tree.Close()
	f.entry.Symbols = idx.extractFileSymbols(f.uri, src, document.NewLineIndex(src), tree.RootNode(), enc)
	f.entry.Symbols.digest = f.entry.Digest
}
