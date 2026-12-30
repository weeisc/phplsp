package analysis

import (
	"fmt"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/lsp"
)

const maxSyntaxDiagnostics = 200

// SyntaxDiagnostics collects LSP diagnostics from tree-sitter ERROR and MISSING nodes.
func SyntaxDiagnostics(v document.View) []lsp.Diagnostic {
	diags := make([]lsp.Diagnostic, 0)
	if v.Root == nil || !v.Root.HasError() {
		return diags
	}
	collectSyntaxErrors(v.Root, v, &diags)
	return diags
}

func collectSyntaxErrors(n *tree_sitter.Node, v document.View, out *[]lsp.Diagnostic) {
	if len(*out) >= maxSyntaxDiagnostics {
		return
	}

	if n.IsMissing() {
		rng := v.Lines.RangeFromNode(n, v.Encoding)
		*out = append(*out, lsp.Diagnostic{
			Range:    rng,
			Severity: lsp.SeverityError,
			Source:   "phplsp",
			Code:     "syntax-missing",
			Message:  fmt.Sprintf("Syntax error: missing %s", n.Kind()),
		})
		return
	}

	if n.IsError() {
		rng := v.Lines.RangeFromNode(n, v.Encoding)
		snippet := strings.TrimSpace(n.Utf8Text(v.Src))
		snippet = strings.ReplaceAll(snippet, "\r\n", " ")
		snippet = strings.ReplaceAll(snippet, "\n", " ")
		if len(snippet) > 40 {
			snippet = snippet[:40] + "..."
		}
		msg := "Syntax error"
		if snippet != "" {
			msg = fmt.Sprintf("Syntax error: unexpected %q", snippet)
		}
		*out = append(*out, lsp.Diagnostic{
			Range:    rng,
			Severity: lsp.SeverityError,
			Source:   "phplsp",
			Code:     "syntax-error",
			Message:  msg,
		})
		// Stop recursing inside an ERROR node to avoid cascading noisy sub-diagnostics.
		return
	}

	if !n.HasError() {
		return
	}

	for i := uint(0); i < n.ChildCount(); i++ {
		if c := n.Child(i); c != nil {
			collectSyntaxErrors(c, v, out)
		}
	}
}
