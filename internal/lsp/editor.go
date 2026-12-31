package lsp

type CodeLensOptions struct {
	ResolveProvider bool `json:"resolveProvider"`
}

type LensData struct {
	URI     string `json:"uri"`
	Version int    `json:"version"`
	Kind    string `json:"kind"`
}

type CodeLens struct {
	Range   Range    `json:"range"`
	Data    LensData `json:"data"`
	Command *Command `json:"command,omitempty"`
}

type Command struct {
	Title     string `json:"title"`
	Command   string `json:"command"`
	Arguments []any  `json:"arguments"`
}

type HierarchyItem struct {
	Name           string     `json:"name"`
	Kind           SymbolKind `json:"kind"`
	Detail         string     `json:"detail,omitempty"`
	URI            string     `json:"uri"`
	Range          Range      `json:"range"`
	SelectionRange Range      `json:"selectionRange"`
}

type CallEdge struct {
	From       *HierarchyItem `json:"from,omitempty"`
	To         *HierarchyItem `json:"to,omitempty"`
	FromRanges []Range        `json:"fromRanges"`
}

type SemanticTokensOptions struct {
	Legend SemanticTokensLegend `json:"legend"`
	Full   SemanticFullOptions  `json:"full"`
}
type SemanticTokensLegend struct {
	TokenTypes     []string `json:"tokenTypes"`
	TokenModifiers []string `json:"tokenModifiers"`
}
type SemanticFullOptions struct {
	Delta bool `json:"delta"`
}
type SemanticTokens struct {
	ResultID string   `json:"resultId,omitempty"`
	Data     []uint32 `json:"data"`
}

type FoldingRange struct {
	StartLine uint32 `json:"startLine"`
	EndLine   uint32 `json:"endLine"`
	Kind      string `json:"kind,omitempty"`
}
type SelectionRange struct {
	Range  Range           `json:"range"`
	Parent *SelectionRange `json:"parent,omitempty"`
}
type DiagnosticOptions struct {
	InterFileDependencies bool `json:"interFileDependencies"`
	WorkspaceDiagnostics  bool `json:"workspaceDiagnostics"`
}
type WorkspaceOptions struct {
	FileOperations map[string]FileOperationRegistration `json:"fileOperations"`
}
type FileOperationRegistration struct {
	Filters []FileOperationFilter `json:"filters"`
}
type FileOperationFilter struct {
	Scheme  string            `json:"scheme"`
	Pattern map[string]string `json:"pattern"`
}
type FileRename struct {
	OldURI string `json:"oldUri"`
	NewURI string `json:"newUri"`
}
