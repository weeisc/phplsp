package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sync"
	"time"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

// All fields are guarded by diagnosticsMu. The initial scan has ticket zero.
// Interactive edits invalidate only the relevant files, never the whole scan.
type workspaceChecks struct {
	published    map[string][]lsp.Diagnostic
	reports      map[string]diagnosticMetadata
	tickets      map[string]uint64
	dirty, names map[string]bool
	last         time.Time
	running      bool
}

func (s *Server) trackChange(uri string, update func()) {
	if !s.cfg.WorkspaceDiagnostics || !s.idx.DiagnosticFile(uri) {
		update()
		return
	}
	uri = document.NormalizeURI(uri)
	old, before := s.idx.Declarations(uri)
	update()
	now, after := s.idx.Declarations(uri)
	s.diagnosticsMu.Lock()
	defer s.diagnosticsMu.Unlock()
	q := &s.workspace
	if q.tickets == nil {
		q.tickets = map[string]uint64{}
	}
	q.tickets[uri]++
	if s.docs.IsOpen(uri) {
		if old == now {
			return
		}
		select {
		case <-s.ready:
		default:
			// The initial pass will already use this live buffer.
			return
		}
	}
	if q.dirty == nil {
		q.dirty = map[string]bool{}
		q.names = map[string]bool{}
	}
	q.dirty[uri] = true
	if old != now {
		for _, name := range append(before, after...) {
			q.names[name] = true
		}
	}
	q.last = time.Now()
	if !q.running {
		q.running = true
		s.work.Add(1)
		go s.recheck()
	}
}

func (s *Server) recheck() {
	defer s.work.Done()
	select {
	case <-s.ctx.Done():
		return
	case <-s.ready:
	}
	docs, err := document.NewManager(s.docs.Encoding())
	if err != nil {
		return
	}
	defer docs.CloseAll()
	q := &s.workspace
	var retry []string
	for s.ctx.Err() == nil {
		s.diagnosticsMu.Lock()
		if len(q.dirty) == 0 {
			q.running = false
			s.diagnosticsMu.Unlock()
			return
		}
		if wait := 250*time.Millisecond - time.Since(q.last); wait > 0 {
			s.diagnosticsMu.Unlock()
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(wait):
			}
			continue
		}
		changed, names := q.dirty, q.names
		q.dirty, q.names = nil, nil
		s.diagnosticsMu.Unlock()
		affected := s.idx.Dependents(names)
		for _, uri := range retry {
			affected[uri] = true
		}
		retry = nil
		// Prioritize open callers and the changed files over other disk buffers.
		var open, disk []string
		for uri := range affected {
			if changed[uri] {
				continue
			}
			if s.docs.IsOpen(uri) {
				open = append(open, uri)
			} else {
				disk = append(disk, uri)
			}
		}
		for uri := range changed {
			if !s.docs.IsOpen(uri) {
				open = append(open, uri)
			}
		}
		files := append(open, disk...)
		s.diagnosticsMu.Lock()
		for _, uri := range files {
			q.tickets[uri]++
		}
		s.diagnosticsMu.Unlock()
		for i, uri := range files {
			if s.ctx.Err() != nil {
				return
			}
			s.diagnosticsMu.Lock()
			ticket := q.tickets[uri]
			if len(q.dirty) > 0 {
				retry = files[i:]
				s.diagnosticsMu.Unlock()
				break
			}
			s.diagnosticsMu.Unlock()
			if v, release := s.docs.Snapshot(uri); v.Root != nil {
				s.publishDiagnostics(&v, s.diagnostics(v))
				release()
			} else {
				release()
				s.checkDisk(docs, uri, ticket, nil, false)
			}
		}
	}
}

func (s *Server) diskDiagnostics(docs *document.Manager, uri string) ([]lsp.Diagnostic, bool) {
	path, ok := config.URIToPath(uri)
	if !ok {
		return nil, false
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 2*1024*1024 {
		return nil, true
	}
	src, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	docs.Open(uri, 0, string(src))
	defer docs.Close(uri)
	var ds []lsp.Diagnostic
	docs.WithDocument(uri, func(v document.View) { ds = s.diagnostics(v).Diagnostics })
	return ds, true
}

func (s *Server) checkDisk(docs *document.Manager, uri string, ticket uint64, ds []lsp.Diagnostic, cached bool) {
	if s.docs.IsOpen(uri) {
		return
	}
	if !cached {
		var ok bool
		ds, ok = s.diskDiagnostics(docs, uri)
		if !ok {
			return
		}
	}
	s.diagnosticsMu.Lock()
	defer s.diagnosticsMu.Unlock()
	if s.ctx.Err() != nil || s.workspace.tickets[uri] != ticket || s.docs.IsOpen(uri) {
		return
	}
	prev := s.workspace.published[uri]
	if len(ds) == 0 && len(prev) == 0 || reflect.DeepEqual(prev, ds) {
		return
	}
	if ds == nil {
		ds = []lsp.Diagnostic{}
	}
	s.sendDiagnostics(lsp.PublishDiagnosticsParams{URI: uri, Diagnostics: ds})
}

// VS Code may restore editor tabs before indexing finishes. These snapshots
// can share the disk cache only if no watcher or edit intervened.
func (s *Server) diskMatchesEditors(uris []string, revision uint64) bool {
	if revision == 0 {
		return true
	}
	buffers := s.docs.OpenSnapshots()
	if uint64(len(buffers)) != revision {
		return false
	}
	for _, uri := range uris {
		if data, ok := buffers[uri]; ok {
			path, _ := config.URIToPath(uri)
			disk, err := os.ReadFile(path)
			if err != nil || !bytes.Equal(data, disk) {
				return false
			}
			delete(buffers, uri)
		}
	}
	return len(buffers) == 0 && s.edits.Load() == revision
}

func (s *Server) scanDiagnostics(stats index.ScanStats, dir string) {
	start := time.Now()
	uris := stats.URIs
	cache, key := s.diagnosticCache(dir, stats.Digest)
	var prior diagnosticCache
	revision := s.edits.Load()
	cacheable := cache != "" && s.diskMatchesEditors(uris, revision)
	if cacheable {
		if data, err := os.ReadFile(cache); err != nil || json.Unmarshal(data, &prior) != nil || prior.Key != key {
			prior.Files = nil
		}
	}
	hit := prior.Files != nil
	var mu sync.Mutex
	processed := 0
	var last time.Time
	progress := func(state string) {
		if s.cfg.IndexProgress && s.ctx.Err() == nil {
			_ = s.transport.SendNotification("phplsp/diagnosticProgress", map[string]any{"state": state, "processed": processed, "total": len(uris), "cached": hit, "elapsedMs": time.Since(start).Milliseconds()})
		}
	}
	progress("scanning")
	var group sync.WaitGroup
	jobs := make(chan string, len(uris))
	for range min(2, runtime.GOMAXPROCS(0)) {
		group.Add(1)
		go func() {
			defer group.Done()
			docs, err := document.NewManager(s.docs.Encoding())
			if err != nil {
				s.logger.Printf("diagnostic parser: %v", err)
				return
			}
			defer docs.CloseAll()
			for uri := range jobs {
				if s.ctx.Err() != nil {
					return
				}
				s.checkDisk(docs, uri, 0, prior.Files[uri], hit)
				mu.Lock()
				processed++
				if time.Since(last) >= 250*time.Millisecond {
					progress("scanning")
					last = time.Now()
				}
				mu.Unlock()
			}
		}()
	}
loop:
	for _, uri := range uris {
		select {
		case <-s.ctx.Done():
			break loop
		case jobs <- uri:
		}
	}
	close(jobs)
	group.Wait()
	if s.ctx.Err() != nil {
		return
	}
	if !hit && cacheable && s.edits.Load() == revision && processed == len(uris) {
		s.diagnosticsMu.Lock()
		files := s.workspace.published
		if files == nil {
			files = map[string][]lsp.Diagnostic{}
		}
		data, err := json.Marshal(diagnosticCache{Key: key, Files: files})
		s.diagnosticsMu.Unlock()
		if err == nil && s.edits.Load() == revision {
			if f, err := os.CreateTemp(dir, "diagnostics-*.tmp"); err == nil {
				defer os.Remove(f.Name())
				_, err = f.Write(data)
				if f.Close() == nil && err == nil {
					_ = os.Rename(f.Name(), cache)
				}
			}
		}
	}
	progress("ready")
	s.logger.Printf("workspace diagnostics: %d files (cached=%t) in %s", processed, hit, time.Since(start).Round(time.Millisecond))
}

type diagnosticCache struct {
	Key   string
	Files map[string][]lsp.Diagnostic
}

func (s *Server) diagnosticCache(dir string, digest [32]byte) (string, string) {
	if dir == "" {
		return "", ""
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s/%s/%s/%t/%x", ServerVersion, s.cfg.PHPVersion, s.docs.Encoding(), s.cfg.IndexVendor, digest)
	fmt.Fprintf(h, "/%q", s.cfg.IndexExclude)
	for _, file := range []string{"composer.json", "composer.lock", "vendor/composer/autoload_classmap.php", "vendor/composer/autoload_psr4.php"} {
		if data, err := os.ReadFile(filepath.Join(s.cfg.RootPath, file)); err == nil {
			fmt.Fprintf(h, "/%s/%x", file, sha256.Sum256(data))
		}
	}
	return filepath.Join(dir, fmt.Sprintf("checks-%x.json", sha256.Sum256([]byte(s.cfg.RootPath)))), fmt.Sprintf("%x", h.Sum(nil))
}
