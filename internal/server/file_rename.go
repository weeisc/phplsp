package server

import (
	"context"
	"encoding/json"

	"github.com/weeisc/phplsp/internal/analysis"
	"github.com/weeisc/phplsp/internal/lsp"
)

func (s *Server) onFileRename(msg lsp.IncomingMessage) {
	var p struct {
		Files []lsp.FileRename `json:"files"`
	}
	if err := json.Unmarshal(msg.Params, &p); err != nil {
		if msg.IsRequest() {
			_ = s.transport.SendError(msg.ID, lsp.CodeInvalidParams, err.Error())
		}
		return
	}
	if msg.Method == "workspace/willRenameFiles" {
		revision := s.edits.Load()
		open := s.docs.OpenSnapshots()
		enc := s.docs.Encoding()
		s.query(msg.ID, nil, func(ctx context.Context) any {
			edit := analysis.FileRenameEdits(ctx, s.idx, s.cfg, p.Files, enc, open)
			if revision != s.edits.Load() {
				return &lsp.ResponseError{Code: lsp.CodeContentModified, Message: "Workspace changed. Request edits again."}
			}
			return edit
		})
		return
	}
	for _, f := range analysis.MovedFiles(s.idx, p.Files) {
		for _, uri := range []string{f.OldURI, f.NewURI} {
			if !s.docs.IsOpen(uri) && s.idx.DiagnosticFile(uri) {
				s.edits.Add(1)
				s.trackChange(uri, func() { s.idx.RefreshWatchedFile(uri, uri == f.OldURI) })
			}
		}
	}
}
