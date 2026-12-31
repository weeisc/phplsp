package server

import (
	"context"
	"encoding/json"

	"github.com/weeisc/phplsp/internal/analysis"
	"github.com/weeisc/phplsp/internal/lsp"
)

func (s *Server) onFormatting(msg lsp.IncomingMessage) {
	var p struct {
		TextDocument lsp.TextDocumentIdentifier `json:"textDocument"`
		Options      lsp.FormattingOptions      `json:"options"`
		Range        *lsp.Range                 `json:"range"`
		Position     *lsp.Position              `json:"position"`
		Ch           string                     `json:"ch"`
	}
	if json.Unmarshal(msg.Params, &p) != nil || p.TextDocument.URI == "" ||
		msg.Method == "textDocument/rangeFormatting" && p.Range == nil ||
		msg.Method == "textDocument/onTypeFormatting" && (p.Position == nil || p.Ch == "") {
		_ = s.transport.SendError(msg.ID, lsp.CodeInvalidParams, "Invalid formatting request")
		return
	}
	var selection *lsp.Range
	var trigger string
	switch msg.Method {
	case "textDocument/rangeFormatting":
		selection = p.Range
	case "textDocument/onTypeFormatting":
		trigger = p.Ch
		selection = &lsp.Range{Start: *p.Position, End: *p.Position}
	}
	v, release := s.docs.Snapshot(p.TextDocument.URI)
	s.runQuery(msg.ID, release, false, func(ctx context.Context) any {
		edits := analysis.FormatPHP(ctx, v, p.Options, selection, trigger)
		if v.Root != nil && !s.current(v) {
			return &lsp.ResponseError{Code: lsp.CodeContentModified, Message: "Document changed during formatting"}
		}
		return edits
	})
}
