package server

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/lsp"
)

type priorDiagnostic struct {
	URI   string `json:"uri"`
	Value string `json:"value"`
}

type diagnosticMetadata struct {
	id      string
	version *int
}

func diagnosticID(ds []lsp.Diagnostic) string {
	if len(ds) == 0 {
		return "clean"
	}
	raw, _ := json.Marshal(ds)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}
func diagnosticReport(ds []lsp.Diagnostic, previous, id string) map[string]any {
	if ds == nil {
		ds = []lsp.Diagnostic{}
	}
	if id == "" {
		id = diagnosticID(ds)
	}
	if previous == id {
		return map[string]any{"kind": "unchanged", "resultId": id}
	}
	return map[string]any{"kind": "full", "resultId": id, "items": ds}
}

func (s *Server) onDiagnosticRequest(msg lsp.IncomingMessage) {
	var p struct {
		TextDocument lsp.TextDocumentIdentifier `json:"textDocument"`
		Previous     string                     `json:"previousResultId"`
		Prior        []priorDiagnostic          `json:"previousResultIds"`
	}
	if err := json.Unmarshal(msg.Params, &p); err != nil {
		_ = s.transport.SendError(msg.ID, lsp.CodeInvalidParams, err.Error())
		return
	}
	if msg.Method == "workspace/diagnostic" {
		// The initial diagnostic pass may outlive indexing by many seconds.
		// A client waiting for it must never occupy an interactive request slot.
		s.runWithSlots(msg.ID, nil, false, s.workspacePull, func(ctx context.Context) any {
			if !s.cfg.WorkspaceDiagnostics {
				return map[string]any{"items": []any{}}
			}
			select {
			case <-ctx.Done():
				return nil
			case <-s.scanDone:
			}
			return s.workspaceReport(ctx, p.Prior)
		})
		return
	}
	uri := p.TextDocument.URI
	v, release := s.docs.Snapshot(uri)
	s.runWithSlots(msg.ID, release, true, s.diagnosticSlot, func(ctx context.Context) any {
		if v.Root != nil {
			payload := s.diagnostics(v)
			if s.pullDiagnostics {
				s.publishDiagnostics(&v, payload)
			}
			return diagnosticReport(payload.Diagnostics, p.Previous, "")
		}
		var ds []lsp.Diagnostic
		if s.idx.DiagnosticFile(uri) {
			if docs, err := document.NewManager(s.docs.Encoding()); err == nil {
				defer docs.CloseAll()
				ds, _ = s.diskDiagnostics(docs, uri)
			}
		}
		return diagnosticReport(ds, p.Previous, "")
	})
}

// Reuse the scan and dependency invalidation queue. Include previous URIs so
// a fixed or deleted file can explicitly clear its last set of diagnostics.
func (s *Server) workspaceReport(ctx context.Context, prior []priorDiagnostic) any {
	ids := map[string]string{}
	for _, p := range prior {
		ids[document.NormalizeURI(p.URI)] = p.Value
	}
	s.diagnosticsMu.Lock()
	type record struct {
		diagnosticMetadata
		ds []lsp.Diagnostic
	}
	snapshot := make(map[string]record, len(s.workspace.published))
	for uri, ds := range s.workspace.published {
		snapshot[uri] = record{s.workspace.reports[uri], ds}
	}
	for uri := range ids {
		if _, ok := snapshot[uri]; !ok {
			snapshot[uri] = record{diagnosticMetadata: s.workspace.reports[uri]}
		}
	}
	s.diagnosticsMu.Unlock()
	keys := make([]string, 0, len(snapshot))
	for uri := range snapshot {
		keys = append(keys, uri)
	}
	slices.Sort(keys)
	items := make([]any, 0, len(keys))
	for _, uri := range keys {
		if ctx.Err() != nil {
			return nil
		}
		entry := snapshot[uri]
		report := diagnosticReport(entry.ds, ids[uri], entry.id)
		report["uri"] = uri
		report["version"] = entry.version
		items = append(items, report)
	}
	return map[string]any{"items": items}
}
