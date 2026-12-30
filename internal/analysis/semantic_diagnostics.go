package analysis

import (
	"fmt"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

// SemanticDiagnostics checks inherited methods, instantiation and readonly writes.
func SemanticDiagnostics(v document.View, idx *index.Index, target config.PHPVersion) []lsp.Diagnostic {
	diags := make([]lsp.Diagnostic, 0)
	if v.Root == nil || idx == nil {
		return diags
	}

	sc := index.ParseFileScope(v.Root, v.Src, 0)
	walkSemantic(v.Root, v, idx, sc, target, "", "", &diags)
	return diags
}

func walkSemantic(n *tree_sitter.Node, v document.View, idx *index.Index, sc *index.FileScope, target config.PHPVersion, curClass, curMethod string, out *[]lsp.Diagnostic) {
	if n.IsError() || n.IsMissing() {
		return
	}

	switch n.Kind() {
	case "class_declaration", "interface_declaration", "enum_declaration", "trait_declaration":
		sc = index.ParseFileScope(v.Root, v.Src, n.StartByte())
		curClass = enclosingClassFQN(n, v.Src, sc)
		if curClass != "" && !n.HasError() {
			checkInheritanceMethods(n, v, idx, sc, curClass, out)
		}
	case "anonymous_class":
		curClass = ""
	case "method_declaration":
		if mn := n.ChildByFieldName("name"); mn != nil {
			curMethod = strings.ToLower(mn.Utf8Text(v.Src))
		}
	case "object_creation_expression":
		if curClass == "" {
			sc = index.ParseFileScope(v.Root, v.Src, n.StartByte())
		}
		checkInstantiation(n, v, idx, sc, curClass, out)
	case "assignment_expression":
		left := n.ChildByFieldName("left")
		if left != nil && left.Kind() == "member_access_expression" {
			obj := left.ChildByFieldName("object")
			prop := left.ChildByFieldName("name")
			if obj != nil && prop != nil && obj.Kind() == "variable_name" {
				varName := obj.Utf8Text(v.Src)
				cls := inferExprClass(obj, v.Src, sc, curClass, idx)
				if cls != "" {
					propName := prop.Utf8Text(v.Src)
					if sym := idx.FindProperty(cls, propName); sym != nil && sym.IsReadonly {
						allowed := false
						if varName == "$this" && cls == curClass {
							if curMethod == "__construct" {
								allowed = true
							} else if curMethod == "__clone" && !target.LessThan(config.PHP83) {
								allowed = true
							}
						}
						if !allowed {
							*out = append(*out, lsp.Diagnostic{
								Range:    v.Lines.RangeFromNode(prop, v.Encoding),
								Severity: lsp.SeverityError,
								Source:   "phplsp",
								Code:     "php-readonly-write",
								Message:  fmt.Sprintf("Cannot modify readonly property %s::$%s outside __construct%s", cls, propName, cloneHint(target)),
							})
						}
					}
				}
			}
		}
	}

	for i := uint(0); i < n.NamedChildCount(); i++ {
		if c := n.NamedChild(i); c != nil {
			walkSemantic(c, v, idx, sc, target, curClass, curMethod, out)
		}
	}
}

func cloneHint(target config.PHPVersion) string {
	if !target.LessThan(config.PHP83) {
		return " or __clone"
	}
	return ""
}
