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
	Full   bool                 `json:"full"`
}
type SemanticTokensLegend struct {
	TokenTypes     []string `json:"tokenTypes"`
	TokenModifiers []string `json:"tokenModifiers"`
}
type SemanticTokens struct {
	Data []uint32 `json:"data"`
}
