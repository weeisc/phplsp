package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/weeisc/phplsp/internal/analysis"
	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

const (
	ServerName    = "phplsp"
	ServerVersion = "0.17.0"
)

// Server coordinates LSP lifecycle, document sync, workspace index, diagnostics, and requests.
type Server struct {
	transport       *lsp.Transport
	docs            *document.Manager
	idx             *index.Index
	cfg             config.Config
	logger          *log.Logger
	initialized     bool
	snippetSupport  bool
	shutting        bool
	exitCode        int
	ctx             context.Context
	cancel          context.CancelFunc
	work            sync.WaitGroup
	ready           chan struct{}
	indexOnce       sync.Once
	slots           chan struct{}
	lensSlots       chan struct{}
	edits           atomic.Uint64
	diagnosticsMu   sync.Mutex
	workspace       workspaceChecks
	pullDiagnostics bool
	scanDone        chan struct{}
	workspacePull   chan struct{}
	phpTokens       bool
	foldLimit       int
	tokensMu        sync.Mutex
	tokenID         uint64
	lastTokens      map[string]tokenSnapshot
	diagnosticSlot  chan struct{}
	pendingMu       sync.Mutex
	pending         map[string]context.CancelFunc
}

func New(r io.Reader, w io.Writer, logger *log.Logger) (*Server, error) {
	if logger == nil {
		logger = log.New(io.Discard, "", 0)
	}
	docs, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		return nil, err
	}
	cfg := config.Default()
	ctx, cancel := context.WithCancel(context.Background())
	return &Server{
		ctx:            ctx,
		cancel:         cancel,
		ready:          make(chan struct{}),
		scanDone:       make(chan struct{}),
		workspacePull:  make(chan struct{}, 1),
		slots:          make(chan struct{}, 2),
		lensSlots:      make(chan struct{}, 2),
		diagnosticSlot: make(chan struct{}, 1),
		pending:        make(map[string]context.CancelFunc),
		transport:      lsp.NewTransport(r, w),
		docs:           docs,
		cfg:            cfg,
		idx:            index.New(cfg, document.EncodingUTF16),
		logger:         logger,
	}, nil
}

// Run processes messages until EOF or an "exit" notification.
// It returns the recommended process exit code (0 after clean shutdown, 1 otherwise).
func (s *Server) Run() int {
	defer s.stop()

	for {
		msg, err := s.transport.ReadMessage()
		if err != nil {
			if errors.Is(err, io.EOF) {
				if s.shutting {
					return 0
				}
				return s.exitCode
			}
			s.logger.Printf("read error: %v", err)
			return 1
		}

		if shouldExit := s.handleMessage(msg); shouldExit {
			return s.exitCode
		}
	}
}

func (s *Server) handleMessage(msg lsp.IncomingMessage) bool {
	if msg.Method == "exit" {
		if s.shutting {
			s.exitCode = 0
		} else {
			s.exitCode = 1
		}
		return true
	}

	if !s.initialized && msg.Method != "initialize" {
		if msg.IsRequest() {
			_ = s.transport.SendError(msg.ID, lsp.CodeServerNotInitialized, "server not initialized")
		}
		return false
	}

	if s.shutting || (s.initialized && msg.Method == "initialize") {
		if msg.IsRequest() {
			_ = s.transport.SendError(msg.ID, lsp.CodeInvalidRequest, "invalid server state")
		}
		return false
	}

	switch msg.Method {
	case "initialize":
		s.onInitialize(msg)
	case "initialized":
		// The language client has installed its notification handlers.
		s.indexOnce.Do(s.startIndex)
	case "shutdown":
		s.shutting = true
		s.cancel()
		_ = s.transport.SendResult(msg.ID, nil)
	case "$/cancelRequest":
		s.cancelRequest(msg.Params)
	case "textDocument/didOpen":
		s.onDidOpen(msg)
	case "textDocument/didChange":
		s.onDidChange(msg)
	case "textDocument/didSave":
		s.onDidSave(msg)
	case "textDocument/didClose":
		s.onDidClose(msg)
	case "codeAction/resolve":
		s.resolveRefactor(msg)
	case "textDocument/prepareRename", "textDocument/rename", "textDocument/implementation", "textDocument/codeAction":
		s.onRefactor(msg)
	case "textDocument/documentSymbol":
		s.onDocumentSymbol(msg)
	case "textDocument/formatting", "textDocument/rangeFormatting", "textDocument/onTypeFormatting":
		s.onFormatting(msg)
	case "textDocument/diagnostic", "workspace/diagnostic":
		s.onDiagnosticRequest(msg)
	case "workspace/willRenameFiles", "workspace/didRenameFiles":
		s.onFileRename(msg)
	case "textDocument/declaration", "textDocument/typeDefinition", "textDocument/selectionRange", "textDocument/foldingRange", "textDocument/semanticTokens/full/delta":
		s.onEditor(msg)
	case "textDocument/definition":
		s.onDefinition(msg)
	case "textDocument/hover":
		s.onHover(msg)
	case "workspace/didChangeWatchedFiles":
		s.onWatchedFiles(msg)
	case "workspace/symbol":
		s.onWorkspaceSymbol(msg)
	case "textDocument/completion":
		s.onCompletion(msg)
	case "textDocument/signatureHelp":
		s.onSignatureHelp(msg)
	case "textDocument/documentHighlight":
		s.onDocumentHighlight(msg)
	case "textDocument/references":
		s.onReferences(msg)
	case "textDocument/codeLens", "codeLens/resolve", "textDocument/prepareCallHierarchy", "textDocument/prepareTypeHierarchy", "callHierarchy/incomingCalls", "callHierarchy/outgoingCalls", "typeHierarchy/supertypes", "typeHierarchy/subtypes", "textDocument/semanticTokens/full":
		s.onEditor(msg)
	case "textDocument/inlayHint":
		s.onInlayHint(msg)
	default:
		if msg.IsRequest() {
			_ = s.transport.SendError(msg.ID, lsp.CodeMethodNotFound, fmt.Sprintf("method not found: %s", msg.Method))
		}
	}
	return false
}

func (s *Server) onInitialize(msg lsp.IncomingMessage) {
	var params lsp.InitializeParams
	if len(msg.Params) > 0 {
		if err := json.Unmarshal(msg.Params, &params); err != nil {
			_ = s.transport.SendError(msg.ID, lsp.CodeInvalidParams, err.Error())
			return
		}
	}

	enc := document.EncodingUTF16
	if params.Capabilities.General != nil && slices.Contains(params.Capabilities.General.PositionEncodings, string(document.EncodingUTF8)) {
		enc = document.EncodingUTF8
	}
	s.docs.SetEncoding(enc)
	s.snippetSupport = params.Capabilities.TextDocument.Completion.CompletionItem.SnippetSupport

	s.cfg = config.Load(params.RootURI, params.InitializationOptions)
	s.idx = index.New(s.cfg, enc)
	s.logger.Printf("initialized (php=%s, root=%q, encoding=%s)", s.cfg.PHPVersion, s.cfg.RootPath, enc)
	s.initialized = true
	s.phpTokens = params.Capabilities.TextDocument.SemanticTokens != nil
	s.foldLimit = params.Capabilities.TextDocument.FoldingRange.RangeLimit
	s.pullDiagnostics = params.Capabilities.TextDocument.Diagnostic != nil
	files := lsp.FileOperationRegistration{Filters: []lsp.FileOperationFilter{
		{Scheme: "file", Pattern: map[string]string{"glob": "**/*.php", "matches": "file"}},
		{Scheme: "file", Pattern: map[string]string{"glob": "**/*", "matches": "folder"}},
	}}

	result := lsp.InitializeResult{
		Capabilities: lsp.ServerCapabilities{
			DocumentFormattingProvider:       true,
			DocumentRangeFormattingProvider:  true,
			DocumentOnTypeFormattingProvider: &lsp.OnTypeFormattingOptions{FirstTriggerCharacter: ";", MoreTriggerCharacter: []string{"}", "\n"}},

			DeclarationProvider:    true,
			TypeDefinitionProvider: true,
			FoldingRangeProvider:   true,
			SelectionRangeProvider: true,
			Workspace:              &lsp.WorkspaceOptions{FileOperations: map[string]lsp.FileOperationRegistration{"willRename": files, "didRename": files}},
			RenameProvider:         &lsp.RenameOptions{PrepareProvider: true},
			ImplementationProvider: true,
			CodeActionProvider:     &lsp.CodeActionOptions{ResolveProvider: true, CodeActionKinds: []string{"quickfix", "refactor.extract", "refactor.rewrite", "source.organizeImports", "source.fixAll.phplsp"}},
			PositionEncoding:       string(enc),
			TextDocumentSync: &lsp.TextDocumentSyncOptions{
				OpenClose: true,
				Change:    lsp.SyncIncremental,
				Save:      &lsp.SaveOptions{IncludeText: false},
			},
			DocumentSymbolProvider:  true,
			DefinitionProvider:      true,
			HoverProvider:           true,
			WorkspaceSymbolProvider: true,
			CompletionProvider: &lsp.CompletionOptions{
				TriggerCharacters: []string{".", ">", ":", "$", `\`, "'", "\""},
			},
			SignatureHelpProvider: &lsp.SignatureHelpOptions{
				TriggerCharacters:   []string{"(", ",", ":"},
				RetriggerCharacters: []string{","},
			},
			DocumentHighlightProvider: true,
			ReferencesProvider:        true,
			InlayHintProvider:         true,
			CodeLensProvider:          &lsp.CodeLensOptions{ResolveProvider: true},
			CallHierarchyProvider:     true,
			TypeHierarchyProvider:     true,
			SemanticTokensProvider:    &lsp.SemanticTokensOptions{Full: lsp.SemanticFullOptions{Delta: true}, Legend: lsp.SemanticTokensLegend{TokenTypes: analysis.EditorTokenTypes, TokenModifiers: analysis.EditorTokenModifiers}},
		},
		ServerInfo: &lsp.ServerInfo{
			Name:    ServerName,
			Version: ServerVersion,
		},
	}
	if s.pullDiagnostics {
		result.Capabilities.DiagnosticProvider = &lsp.DiagnosticOptions{InterFileDependencies: true, WorkspaceDiagnostics: s.cfg.WorkspaceDiagnostics}
	}
	if err := s.transport.SendResult(msg.ID, result); err != nil {
		s.logger.Printf("send initialize result error: %v", err)
	}
	if !s.cfg.IndexProgress {
		s.indexOnce.Do(s.startIndex)
	}
}

func (s *Server) onDidOpen(msg lsp.IncomingMessage) {
	var params lsp.DidOpenTextDocumentParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		s.logger.Printf("didOpen decode error: %v", err)
		return
	}
	s.docs.Open(params.TextDocument.URI, params.TextDocument.Version, params.TextDocument.Text)
	s.syncEditor(params.TextDocument.URI)
}

func (s *Server) onDidChange(msg lsp.IncomingMessage) {
	var params lsp.DidChangeTextDocumentParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		s.logger.Printf("didChange decode error: %v", err)
		return
	}
	if !s.docs.Change(params.TextDocument.URI, params.TextDocument.Version, params.ContentChanges) {
		s.logger.Printf("didChange for unopened document: %s", params.TextDocument.URI)
		return
	}
	s.trackChange(params.TextDocument.URI, func() {
		s.docs.WithDocument(params.TextDocument.URI, func(v document.View) {
			s.edits.Add(1)
			s.idx.UpdateDocument(v)
			s.scheduleDiagnostics(v.URI, v.Version, v.Lines)
		})
	})
}

func (s *Server) onDidSave(msg lsp.IncomingMessage) {
	var params lsp.DidSaveTextDocumentParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		s.logger.Printf("didSave decode error: %v", err)
		return
	}
	if params.Text != nil {
		s.docs.Open(params.TextDocument.URI, 0, *params.Text)
	}
	s.syncEditor(params.TextDocument.URI)
}

func (s *Server) onDidClose(msg lsp.IncomingMessage) {
	var params lsp.DidCloseTextDocumentParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		s.logger.Printf("didClose decode error: %v", err)
		return
	}
	s.edits.Add(1)
	s.docs.Close(params.TextDocument.URI)
	s.tokensMu.Lock()
	delete(s.lastTokens, document.NormalizeURI(params.TextDocument.URI))
	s.tokensMu.Unlock()
	// Revert index entry back to on-disk state so closed workspace files remain searchable.
	s.trackChange(params.TextDocument.URI, func() { s.idx.ReloadFile(params.TextDocument.URI) })
	s.publishDiagnostics(nil, lsp.PublishDiagnosticsParams{
		URI:         params.TextDocument.URI,
		Diagnostics: []lsp.Diagnostic{},
	})
}

func (s *Server) onDocumentSymbol(msg lsp.IncomingMessage) {
	var params lsp.DocumentSymbolParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		_ = s.transport.SendError(msg.ID, lsp.CodeInvalidParams, err.Error())
		return
	}

	symbols := make([]lsp.DocumentSymbol, 0)
	s.docs.WithDocument(params.TextDocument.URI, func(v document.View) {
		symbols = analysis.DocumentSymbols(v)
	})

	if err := s.transport.SendResult(msg.ID, symbols); err != nil {
		s.logger.Printf("send documentSymbol error: %v", err)
	}
}

func (s *Server) onDefinition(msg lsp.IncomingMessage) {
	var params lsp.DefinitionParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		_ = s.transport.SendError(msg.ID, lsp.CodeInvalidParams, err.Error())
		return
	}

	var locs []lsp.Location
	s.docs.WithDocument(params.TextDocument.URI, func(v document.View) {
		locs = analysis.Definition(v, s.idx, params.Position)
	})
	if len(locs) == 0 {
		_ = s.transport.SendResult(msg.ID, nil)
		return
	}
	_ = s.transport.SendResult(msg.ID, locs)
}

func (s *Server) onHover(msg lsp.IncomingMessage) {
	var params lsp.HoverParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		_ = s.transport.SendError(msg.ID, lsp.CodeInvalidParams, err.Error())
		return
	}

	var hover *lsp.Hover
	if !s.docs.WithDocument(params.TextDocument.URI, func(v document.View) {
		hover = analysis.Hover(v, s.idx, params.Position)
	}) {
		hover = analysis.Hover(document.View{URI: params.TextDocument.URI}, s.idx, params.Position)
	}
	_ = s.transport.SendResult(msg.ID, hover)
}

func (s *Server) onWatchedFiles(msg lsp.IncomingMessage) {
	var params struct {
		Changes []struct {
			URI  string `json:"uri"`
			Type int    `json:"type"`
		} `json:"changes"`
	}
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		s.logger.Printf("didChangeWatchedFiles decode error: %v", err)
		return
	}
	for _, event := range params.Changes {
		if event.Type >= 1 && event.Type <= 3 && !s.docs.IsOpen(event.URI) {
			s.edits.Add(1)
			s.trackChange(event.URI, func() { s.idx.RefreshWatchedFile(event.URI, event.Type == 3) })
		}
	}
}

func (s *Server) onWorkspaceSymbol(msg lsp.IncomingMessage) {
	var params lsp.WorkspaceSymbolParams
	if len(msg.Params) > 0 {
		if err := json.Unmarshal(msg.Params, &params); err != nil {
			_ = s.transport.SendError(msg.ID, lsp.CodeInvalidParams, err.Error())
			return
		}
	}
	s.query(msg.ID, nil, func(ctx context.Context) any {
		return s.idx.SearchSymbolsContext(ctx, params.Query, 100)
	})
}

func (s *Server) onCompletion(msg lsp.IncomingMessage) {
	var params lsp.CompletionParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		_ = s.transport.SendError(msg.ID, lsp.CodeInvalidParams, err.Error())
		return
	}
	list := lsp.CompletionList{Items: make([]lsp.CompletionItem, 0)}
	var indexing bool
	select {
	case <-s.ready:
	default:
		indexing = true
	}
	s.docs.WithDocument(params.TextDocument.URI, func(v document.View) {
		if params.Context != nil && params.Context.TriggerCharacter == "." {
			if _, ok := analysis.LaravelCompletionKey(v, s.idx, params.Position); !ok {
				return
			}
		}
		list = analysis.Completion(v, s.idx, s.cfg.PHPVersion, params.Position)
		if !s.snippetSupport {
			for i := range list.Items {
				item := &list.Items[i]
				if item.InsertTextFormat == lsp.InsertTextSnippet {
					item.InsertTextFormat = lsp.InsertTextPlain
					item.InsertText = item.Label
					if item.Kind == lsp.CompletionSnippet {
						item.Kind = lsp.CompletionKeyword
					}
				}
			}
		}
		list.IsIncomplete = list.IsIncomplete || indexing
	})
	_ = s.transport.SendResult(msg.ID, list)
}

func (s *Server) onSignatureHelp(msg lsp.IncomingMessage) {
	var params lsp.SignatureHelpParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		_ = s.transport.SendError(msg.ID, lsp.CodeInvalidParams, err.Error())
		return
	}
	var help *lsp.SignatureHelp
	s.docs.WithDocument(params.TextDocument.URI, func(v document.View) {
		help = analysis.SignatureHelp(v, s.idx, params.Position)
	})
	_ = s.transport.SendResult(msg.ID, help)
}

func (s *Server) onDocumentHighlight(msg lsp.IncomingMessage) {
	var params lsp.DocumentHighlightParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		_ = s.transport.SendError(msg.ID, lsp.CodeInvalidParams, err.Error())
		return
	}
	hls := make([]lsp.DocumentHighlight, 0)
	s.docs.WithDocument(params.TextDocument.URI, func(v document.View) {
		hls = analysis.DocumentHighlight(v, params.Position)
	})
	_ = s.transport.SendResult(msg.ID, hls)
}

func (s *Server) onReferences(msg lsp.IncomingMessage) {
	var params lsp.ReferenceParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		_ = s.transport.SendError(msg.ID, lsp.CodeInvalidParams, err.Error())
		return
	}
	if key, ok := s.idx.LaravelKeyAt(params.TextDocument.URI, params.Position); ok {
		_ = s.transport.SendResult(msg.ID, s.idx.LaravelLocations(key, params.Context.IncludeDeclaration, true))
		return
	}
	v, release := s.docs.Snapshot(params.TextDocument.URI)
	openBufs := s.docs.OpenSnapshots()
	s.query(msg.ID, release, func(ctx context.Context) any {
		return analysis.ReferencesContext(ctx, v, s.idx, params.Position, params.Context.IncludeDeclaration, openBufs)
	})
}

func (s *Server) onInlayHint(msg lsp.IncomingMessage) {
	var params lsp.InlayHintParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		_ = s.transport.SendError(msg.ID, lsp.CodeInvalidParams, err.Error())
		return
	}
	hints := make([]lsp.InlayHint, 0)
	s.docs.WithDocument(params.TextDocument.URI, func(v document.View) {
		hints = analysis.InlayHints(v, s.idx, params.Range)
	})
	_ = s.transport.SendResult(msg.ID, hints)
}

func (s *Server) syncEditor(uri string) {
	s.trackChange(uri, func() { s.syncIndexAndDiagnostics(uri) })
}

func (s *Server) syncIndexAndDiagnostics(uri string) {
	var payload lsp.PublishDiagnosticsParams
	if s.docs.WithDocument(uri, func(v document.View) {
		s.edits.Add(1)
		s.idx.UpdateDocument(v)
		if s.pullDiagnostics || len(v.Src) > 16*1024 {
			s.scheduleDiagnostics(v.URI, v.Version, v.Lines)
			return
		}
		payload = s.diagnostics(v)
	}) && payload.URI != "" {
		s.publishDiagnostics(nil, payload)
	}
}

func (s *Server) diagnostics(v document.View) lsp.PublishDiagnosticsParams {
	diags := analysis.SyntaxDiagnostics(v)
	diags = append(diags, analysis.ImportDiagnostics(v)...)
	diags = append(diags, analysis.VersionDiagnostics(v, s.cfg.PHPVersion)...)
	diags = append(diags, analysis.SemanticDiagnostics(v, s.idx, s.cfg.PHPVersion)...)
	var readyIndex *index.Index
	select {
	case <-s.ready:
		readyIndex = s.idx
	default:
	}
	diags = append(diags, analysis.FlowDiagnostics(v, readyIndex)...)
	return lsp.PublishDiagnosticsParams{URI: v.URI, Version: &v.Version, Diagnostics: diags}
}

func (s *Server) current(v document.View) bool {
	current := false
	s.docs.WithDocument(v.URI, func(live document.View) { current = live.Lines == v.Lines && live.Version == v.Version })
	return current
}

func (s *Server) refreshDiagnostics() {
	for uri := range s.docs.OpenSnapshots() {
		if s.ctx.Err() != nil {
			return
		}
		v, release := s.docs.Snapshot(uri)
		if v.Root != nil {
			s.publishDiagnostics(&v, s.diagnostics(v))
		}
		release()
	}
}

func (s *Server) publishDiagnostics(snapshot *document.View, payload lsp.PublishDiagnosticsParams) {
	// Serialize background results with didChange/didClose without holding
	// the document manager lock during transport writes.
	s.diagnosticsMu.Lock()
	defer s.diagnosticsMu.Unlock()
	if snapshot != nil && (s.ctx.Err() != nil || !s.current(*snapshot)) {
		return
	}
	s.sendDiagnostics(payload)
}

// Called with diagnosticsMu held. Remember only outstanding results so a
// clean workspace does not send thousands of empty notifications.
func (s *Server) sendDiagnostics(payload lsp.PublishDiagnosticsParams) {
	if s.cfg.WorkspaceDiagnostics {
		key := document.NormalizeURI(payload.URI)
		if len(payload.Diagnostics) > 0 {
			if s.workspace.published == nil {
				s.workspace.published = map[string][]lsp.Diagnostic{}
			}
			s.workspace.published[key] = payload.Diagnostics
		} else {
			delete(s.workspace.published, key)
		}
	}
	if s.pullDiagnostics {
		if s.cfg.WorkspaceDiagnostics {
			uri := document.NormalizeURI(payload.URI)
			if len(payload.Diagnostics) == 0 && payload.Version == nil {
				delete(s.workspace.reports, uri)
			} else {
				if s.workspace.reports == nil {
					s.workspace.reports = map[string]diagnosticMetadata{}
				}
				s.workspace.reports[uri] = diagnosticMetadata{id: diagnosticID(payload.Diagnostics), version: payload.Version}
			}
		}
		return
	}
	if err := s.transport.SendNotification("textDocument/publishDiagnostics", payload); err != nil {
		s.logger.Printf("publishDiagnostics error: %v", err)
	}
}
