package server

import (
	"context"
	"encoding/json"

	"github.com/weeisc/phplsp/internal/analysis"
	"github.com/weeisc/phplsp/internal/lsp"
)

func (s *Server) onEditor(msg lsp.IncomingMessage) {
	var p struct {
		lsp.TextDocumentPositionParams
		lsp.CodeLens
		Item lsp.HierarchyItem `json:"item"`
	}
	if err := json.Unmarshal(msg.Params, &p); err != nil {
		_ = s.transport.SendError(msg.ID, lsp.CodeInvalidParams, err.Error())
		return
	}
	switch msg.Method {
	case "typeHierarchy/subtypes", "typeHierarchy/supertypes":
		s.query(msg.ID, nil, func(ctx context.Context) any {
			return analysis.TypeHierarchy(ctx, s.idx, p.Item, msg.Method == "typeHierarchy/subtypes")
		})
		return
	case "callHierarchy/incomingCalls", "callHierarchy/outgoingCalls":
		open := s.docs.OpenSnapshots()
		enc := s.docs.Encoding()
		s.query(msg.ID, nil, func(ctx context.Context) any {
			return analysis.CallHierarchy(ctx, s.idx, p.Item, msg.Method == "callHierarchy/incomingCalls", enc, open)
		})
		return
	}
	slots := s.slots
	uri := p.TextDocument.URI
	var open map[string][]byte
	if msg.Method == "codeLens/resolve" {
		slots = s.lensSlots
		uri = p.Data.URI
		open = s.docs.OpenSnapshots()
	}
	v, release := s.docs.Snapshot(uri)
	wait := msg.Method != "textDocument/codeLens" && msg.Method != "textDocument/semanticTokens/full"
	s.runWithSlots(msg.ID, release, wait, slots, func(ctx context.Context) any {
		switch msg.Method {
		case "textDocument/codeLens":
			return analysis.CodeLenses(v, s.idx)
		case "codeLens/resolve":
			return analysis.ResolveLens(ctx, p.CodeLens, v, s.idx, open)
		case "textDocument/semanticTokens/full":
			return analysis.SemanticTokens(ctx, v, s.idx)
		default:
			return analysis.PrepareHierarchy(v, s.idx, p.Position, msg.Method == "textDocument/prepareTypeHierarchy")
		}
	})
}
