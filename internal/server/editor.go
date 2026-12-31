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
		Positions []lsp.Position    `json:"positions"`
		Previous  string            `json:"previousResultId"`
		Item      lsp.HierarchyItem `json:"item"`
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
	wait := msg.Method == "codeLens/resolve" || msg.Method == "textDocument/prepareCallHierarchy" || msg.Method == "textDocument/prepareTypeHierarchy"
	s.runWithSlots(msg.ID, release, wait, slots, func(ctx context.Context) any {
		switch msg.Method {
		case "textDocument/codeLens":
			return analysis.CodeLenses(v, s.idx)
		case "codeLens/resolve":
			return analysis.ResolveLens(ctx, p.CodeLens, v, s.idx, open)
		case "textDocument/semanticTokens/full":
			return s.tokens(ctx, v, "")
		case "textDocument/semanticTokens/full/delta":
			return s.tokens(ctx, v, p.Previous)
		case "textDocument/declaration":
			return analysis.Declaration(v, s.idx, p.Position)
		case "textDocument/typeDefinition":
			return analysis.TypeDefinition(v, s.idx, p.Position)
		case "textDocument/foldingRange":
			return analysis.FoldingRanges(ctx, v, s.foldLimit)
		case "textDocument/selectionRange":
			return analysis.SelectionRanges(v, p.Positions)
		default:
			return analysis.PrepareHierarchy(v, s.idx, p.Position, msg.Method == "textDocument/prepareTypeHierarchy")
		}
	})
}
