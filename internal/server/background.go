package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/weeisc/phplsp/internal/analysis"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func (s *Server) startIndex() {
	s.work.Add(1)
	go func() {
		defer s.work.Done()
		defer close(s.scanDone)

		started := time.Now()
		dir, err := os.UserCacheDir()
		if err == nil {
			dir = filepath.Join(dir, "phplsp")
		} else {
			dir = ""
		}
		report := func(state string, stats index.ScanStats) {
			if s.cfg.IndexProgress && s.ctx.Err() == nil {
				_ = s.transport.SendNotification("phplsp/indexProgress", map[string]any{
					"state": state, "total": stats.Total, "processed": stats.Processed,
					"files": stats.Files, "cached": stats.Hits, "elapsedMs": time.Since(started).Milliseconds(),
				})
			}
		}
		report("scanning", index.ScanStats{})
		var last time.Time
		progress := func(stats index.ScanStats) {
			if time.Since(last) >= 100*time.Millisecond {
				report("indexing", stats)
				last = time.Now()
			}
		}
		stats := s.idx.ScanWorkspace(s.ctx, dir, progress, s.openDependencies())
		close(s.ready)
		if s.ctx.Err() != nil {
			return
		}
		report("ready", stats)
		if stats.CacheError != nil {
			s.logger.Printf("index cache: %v", stats.CacheError)
		}
		s.logger.Printf("indexed %d files (%d cached) in %s", stats.Files, stats.Hits, time.Since(started).Round(time.Millisecond))
		if stats.Files > 0 {
			s.refreshDiagnostics()
		}
		if len(stats.URIs) > 0 && s.ctx.Err() == nil {
			s.scanDiagnostics(stats, dir)
		}
	}()
}

// Only inspect new or changed snapshots. This closure lives for one scan.
func (s *Server) openDependencies() func() []string {
	var revision uint64
	previous := map[string]*document.LineIndex{}
	return func() []string {
		current := s.edits.Load()
		if current == revision {
			return nil
		}
		revision = current
		var names []string
		next := map[string]*document.LineIndex{}
		for uri := range s.docs.OpenSnapshots() {
			if s.ctx.Err() != nil {
				break
			}
			v, release := s.docs.Snapshot(uri)
			if v.Root != nil {
				if previous[uri] != v.Lines {
					names = append(names, analysis.DirectDependencies(v)...)
				}
				next[uri] = v.Lines
			}
			release()
		}
		previous = next
		return names
	}
}

func (s *Server) stop() {
	s.cancel()
	s.work.Wait()
	s.docs.CloseAll()
}

func (s *Server) cancelRequest(params json.RawMessage) {
	var p struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	s.pendingMu.Lock()
	defer s.pendingMu.Unlock()
	if cancel := s.pending[string(p.ID)]; cancel != nil {
		cancel()
	}
}

// Workspace queries wait for a complete scan outside the message loop.
// A bounded number of concurrent searches limits parser and disk pressure.
func (s *Server) query(id json.RawMessage, release func(), run func(context.Context) any) {
	s.runQuery(id, release, true, run)
}

func (s *Server) runQuery(id json.RawMessage, release func(), waitForIndex bool, run func(context.Context) any) {
	s.runWithSlots(id, release, waitForIndex, s.slots, run)
}

// Automatic lens resolution must not queue ahead of explicit user searches.
func (s *Server) runWithSlots(id json.RawMessage, release func(), waitForIndex bool, slots chan struct{}, run func(context.Context) any) {
	key := string(id)
	ctx, cancel := context.WithCancel(s.ctx)
	s.pendingMu.Lock()
	s.pending[key] = cancel
	s.pendingMu.Unlock()
	s.work.Add(1)
	go func() {
		defer s.work.Done()
		defer cancel()
		if release != nil {
			defer release()
		}
		var result any
		if waitForIndex {
			select {
			case <-ctx.Done():
			case <-s.ready:
			}
		}
		select {
		case <-ctx.Done():
		case slots <- struct{}{}:
			if ctx.Err() == nil {
				result = run(ctx)
			}
			<-slots
		}
		s.pendingMu.Lock()
		delete(s.pending, key)
		s.pendingMu.Unlock()
		if ctx.Err() != nil {
			_ = s.transport.SendError(id, lsp.CodeRequestCancelled, "request cancelled")
			return
		}
		if failure, ok := result.(*lsp.ResponseError); ok {
			_ = s.transport.SendError(id, failure.Code, failure.Message)
			return
		}
		_ = s.transport.SendResult(id, result)
	}()
}

// Keep interactive requests independent of a diagnostic pass. Wait for the
// edit burst to settle before cloning the AST, and bound concurrent work.
func (s *Server) scheduleDiagnostics(uri string, version int, lines *document.LineIndex) {
	if s.pullDiagnostics && !s.cfg.WorkspaceDiagnostics {
		return
	}
	s.work.Add(1)
	go func() {
		defer s.work.Done()
		select {
		case <-s.ctx.Done():
			return
		case <-time.After(150 * time.Millisecond):
		}
		if !s.current(document.View{URI: uri, Version: version, Lines: lines}) {
			return
		}
		select {
		case <-s.ctx.Done():
			return
		case s.diagnosticSlot <- struct{}{}:
		}
		defer func() { <-s.diagnosticSlot }()
		v, release := s.docs.Snapshot(uri)
		defer release()
		if v.Root != nil && v.Lines == lines && v.Version == version && s.ctx.Err() == nil {
			s.publishDiagnostics(&v, s.diagnostics(v))
		}
	}()
}
