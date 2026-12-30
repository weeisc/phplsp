package server

import (
	"context"
	"encoding/json"

	"github.com/weeisc/phplsp/internal/analysis"
	"github.com/weeisc/phplsp/internal/lsp"
)

// Only workspace-wide edits need the index barrier and all open buffers.
func (s *Server) onRefactor(msg lsp.IncomingMessage) {
	var p lsp.RenameParams
	var action lsp.CodeActionParams
	var err error
	if msg.Method == "textDocument/codeAction" {
		err = json.Unmarshal(msg.Params, &action)
		p.TextDocument = action.TextDocument
	} else {
		err = json.Unmarshal(msg.Params, &p)
	}
	if err != nil || p.TextDocument.URI == "" {
		_ = s.transport.SendError(msg.ID, lsp.CodeInvalidParams, "invalid document or parameters")
		return
	}
	v, release := s.docs.Snapshot(p.TextDocument.URI)
	if v.Root == nil {
		release()
		_ = s.transport.SendResult(msg.ID, nil)
		return
	}
	local := false
	switch msg.Method {
	case "textDocument/rename", "textDocument/prepareRename":
		local = analysis.IsLocalRename(v, p.Position)
	case "textDocument/codeAction":
		local = analysis.LocalCodeActions(v, action)
	}
	revision := s.edits.Load()
	var buffers map[string][]byte
	if !local && msg.Method == "textDocument/rename" {
		buffers = s.docs.OpenSnapshots()
	}
	s.runQuery(msg.ID, release, !local, func(ctx context.Context) any {
		var result any
		switch msg.Method {
		case "textDocument/implementation":
			return analysis.Implementations(ctx, v, s.idx, p.Position)
		case "textDocument/prepareRename":
			result = analysis.PrepareRename(v, s.idx, p.Position, s.cfg.RootPath)
		case "textDocument/rename":
			edit, err := analysis.Rename(ctx, v, s.idx, p.Position, p.NewName, s.cfg.RootPath, buffers)
			if err != nil {
				return &lsp.ResponseError{Code: lsp.CodeInvalidParams, Message: err.Error()}
			}
			result = edit
		case "textDocument/codeAction":
			idx := s.idx
			if local {
				idx = nil
			}
			result = analysis.CodeActions(ctx, v, idx, action, s.cfg.PHPVersion)
		}
		if local && !s.current(v) || !local && revision != s.edits.Load() {
			return &lsp.ResponseError{Code: lsp.CodeContentModified, Message: "Workspace changed. Request edits again."}
		}
		return result
	})
}

// PSR renames can touch many files. Resolve them only after the user
// selects the action, against fresh open buffers and the original version.
func (s *Server) resolveRefactor(msg lsp.IncomingMessage) {
	var a lsp.CodeAction
	if json.Unmarshal(msg.Params, &a) != nil || a.Kind != "refactor.rewrite.psr" || a.Data == nil {
		_ = s.transport.SendError(msg.ID, lsp.CodeInvalidParams, "Invalid refactoring")
		return
	}
	d := a.Data
	v, release := s.docs.Snapshot(d.URI)
	rev := s.edits.Load()
	buffers := s.docs.OpenSnapshots()
	s.query(msg.ID, release, func(ctx context.Context) any {
		if v.Root == nil || d.Version != v.Version {
			return &lsp.ResponseError{Code: lsp.CodeContentModified, Message: "Document changed. Request edits again."}
		}
		edit, err := analysis.ResolvePSR(ctx, v, s.idx, *d, s.cfg.RootPath, buffers)
		if err != nil {
			return &lsp.ResponseError{Code: lsp.CodeInvalidParams, Message: err.Error()}
		}
		if rev != s.edits.Load() {
			return &lsp.ResponseError{Code: lsp.CodeContentModified, Message: "Workspace changed. Request edits again."}
		}
		a.Edit = edit
		return a
	})
}
