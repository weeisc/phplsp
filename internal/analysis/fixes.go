package analysis

import (
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/lsp"
)

// Only syntax-preserving replacements qualify for source.fixAll. Compute
// ranges on this snapshot rather than trusting old client diagnostics.
func versionFix(v document.View, d lsp.Diagnostic, target config.PHPVersion) (string, lsp.TextEdit) {
	start := v.Lines.OffsetFromPosition(d.Range.Start, v.Encoding)
	end := v.Lines.OffsetFromPosition(d.Range.End, v.Encoding)
	n := v.Root.NamedDescendantForByteRange(uint(start), uint(end))
	if n == nil {
		return "", lsp.TextEdit{}
	}
	if n.Kind() == "dynamic_variable_name" {
		raw := n.Utf8Text(v.Src)
		if strings.HasPrefix(raw, "${") && strings.HasSuffix(raw, "}") && len(raw) > 3 && identifier.MatchString(raw[2:len(raw)-1]) {
			return "Use modern string interpolation", lsp.TextEdit{Range: d.Range, NewText: "{$" + raw[2:]}
		}
	}
	if p := n.Parent(); p != nil && p.Kind() == "simple_parameter" && !target.LessThan(config.PHP84) {
		typ, value := p.ChildByFieldName("type"), p.ChildByFieldName("default_value")
		if typ == nil || value == nil || value.Kind() != "null" || explicitNullable(typ, v.Src) {
			return "", lsp.TextEdit{}
		}
		// Introducing ?T before a required parameter would trigger another diagnostic.
		for next := p.NextNamedSibling(); next != nil; next = next.NextNamedSibling() {
			if next.Kind() != "comment" && next.Kind() != "variadic_parameter" && next.ChildByFieldName("default_value") == nil {
				return "", lsp.TextEdit{}
			}
		}
		pos, text := typ.StartByte(), "?"
		switch typ.Kind() {
		case "named_type", "primitive_type":
		case "union_type", "disjunctive_normal_form_type":
			pos, text = typ.EndByte(), "|null"
		default:
			return "", lsp.TextEdit{}
		}
		return "Make parameter explicitly nullable", lsp.TextEdit{Range: v.Lines.RangeFromBytes(pos, pos, v.Encoding), NewText: text}
	}
	return "", lsp.TextEdit{}
}

// Discarding a return value may change object lifetimes. Offer this as an
// individual action only, retaining the entire call and any side effects.
func unusedAssignment(v document.View, at *tree_sitter.Node) (lsp.TextEdit, lsp.Diagnostic, bool) {
	left := findAncestorKind(at, "variable_name")
	if left != nil && findEnclosingCallable(left) != nil {
		a := left.Parent()
		if a.Kind() == "assignment_expression" && fieldEqual(a, "left", left) && a.Parent().Kind() == "expression_statement" {
			rhs := a.ChildByFieldName("right")
			if rhs != nil && strings.TrimSpace(string(v.Src[left.EndByte():rhs.StartByte()])) == "=" {
				switch rhs.Kind() {
				case "function_call_expression", "member_call_expression", "scoped_call_expression", "nullsafe_member_call_expression":
					for _, d := range FlowDiagnostics(v, nil) {
						if d.Code == "php-unused-variable" && d.Range == v.Lines.RangeFromNode(left, v.Encoding) {
							return lsp.TextEdit{Range: v.Lines.RangeFromBytes(left.StartByte(), rhs.StartByte(), v.Encoding)}, d, true
						}
					}
				}
			}
		}
	}
	return lsp.TextEdit{}, lsp.Diagnostic{}, false
}
