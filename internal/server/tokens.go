package server

import (
	"context"
	"strconv"

	"github.com/weeisc/phplsp/internal/analysis"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/lsp"
)

type tokenSnapshot struct {
	lsp.SemanticTokens
	blocks   analysis.TokenCache
	lines    *document.LineIndex
	revision uint64
}

// Keep only the latest result for each open document. An unknown id (including
// one evicted by a competing request) always receives a complete replacement.
func (s *Server) tokens(ctx context.Context, v document.View, previous string) any {
	key := document.NormalizeURI(v.URI)
	revision := s.edits.Load() + 1
	select {
	case <-s.ready:
	default:
		revision = 0
	}
	s.tokensMu.Lock()
	cached := s.lastTokens[key]
	s.tokensMu.Unlock()
	if revision != 0 && v.Root != nil && cached.lines == v.Lines && cached.revision == revision {
		if previous == cached.ResultID {
			return map[string]any{"resultId": previous, "edits": []any{}}
		}
		return cached.SemanticTokens
	}
	next, blocks := analysis.IncrementalTokens(ctx, v, s.idx, s.phpTokens, cached.blocks)
	if v.Root == nil || ctx.Err() != nil {
		return next
	}
	s.tokensMu.Lock()
	defer s.tokensMu.Unlock()
	if !s.current(v) {
		return next
	}
	prior := s.lastTokens[key]
	s.tokenID++
	next.ResultID = strconv.FormatUint(s.tokenID, 10)
	if s.lastTokens == nil {
		s.lastTokens = map[string]tokenSnapshot{}
	}
	s.lastTokens[key] = tokenSnapshot{next, blocks, v.Lines, revision}
	if previous == "" || previous != prior.ResultID {
		return next
	}
	a, b := prior.Data, next.Data
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	for len(a) > i && len(b) > i && a[len(a)-1] == b[len(b)-1] {
		a = a[:len(a)-1]
		b = b[:len(b)-1]
	}
	edits := []any{}
	if i < len(a) || i < len(b) {
		edits = append(edits, map[string]any{"start": i, "deleteCount": len(a) - i, "data": b[i:]})
	}
	return map[string]any{"resultId": next.ResultID, "edits": edits}
}
