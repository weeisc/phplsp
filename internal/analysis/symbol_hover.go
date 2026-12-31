package analysis

import (
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func localHover(v document.View, idx *index.Index, node *tree_sitter.Node, loc *lsp.Location) (*index.Symbol, string) {
	variable := findAncestorKind(node, "variable_name")
	if variable == nil {
		return nil, ""
	}
	name := variable.Utf8Text(v.Src)
	typ := variableType(v, idx, variable)
	sym := &index.Symbol{Kind: lsp.SymbolVariable, Name: name}
	role := "Variable"
	fn := variableScope(variable, name, v.Src)
	if fn != nil {
		if n := fn.ChildByFieldName("name"); n != nil {
			sym.Container = n.Utf8Text(v.Src) + "()"
		}
	}
	if loc != nil {
		off := uint(v.Lines.OffsetFromPosition(loc.Range.Start, v.Encoding))
		if off <= variable.StartByte() {
			sym.URI, sym.SelectionRange = loc.URI, loc.Range
			decl := findAncestorKind(nodeAtOffset(v.Root, off), "variable_name")
			if decl != nil && decl.Parent() != nil {
				p := decl.Parent()
				switch p.Kind() {
				case "simple_parameter", "variadic_parameter", "property_promotion_parameter":
					role = "Parameter"
					if typ == "" {
						typ = "mixed"
						if n := p.ChildByFieldName("type"); n != nil {
							typ = n.Utf8Text(v.Src)
						}
					}
					if d := p.ChildByFieldName("default_value"); d != nil {
						sym.Initializer = index.InitializerPreview(d, v.Src)
					}
					if fn != nil {
						sym.Doc = parameterDescription(index.PrecedingPHPDoc(fn, v.Src), name)
					}
				case "foreach_statement", "pair":
					if typ == "" && off == variable.StartByte() {
						typ = "mixed"
					}
				case "assignment_expression", "reference_assignment_expression":
					doc := index.PrecedingPHPDoc(p.Parent(), v.Src)
					if strings.Contains(doc, "@var") {
						sym.Doc = doc
					}
				}
			}
		}
	}
	if typ == "" {
		return nil, ""
	}
	sym.Detail = strings.TrimSpace(typ + " " + name)
	return sym, role
}

func parameterDescription(doc, name string) string {
	if doc == "" {
		return ""
	}
	h := describeSymbol(&index.Symbol{Doc: doc})
	return h.paramDocs[strings.TrimPrefix(name, "$")]
}

func shortSymbol(name string) string { return name[strings.LastIndex(name, "\\")+1:] }

func typeList(names []string) string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		out = append(out, shortSymbol(name))
	}
	return strings.Join(out, ", ")
}

// The signature uses the short PHP spelling. The heading retains the
// namespace or the declaring type, including inherited members.
func (h *symbolHelp) hoverHeading(sym *index.Symbol, idx *index.Index, v document.View, node *tree_sitter.Node, role string) string {
	owner := sym.Container
	switch sym.Kind {
	case lsp.SymbolClass, lsp.SymbolInterface, lsp.SymbolEnum:
		ts := idx.FindType(sym.FQN)
		role = "Class"
		prefix := ""
		if sym.Kind == lsp.SymbolInterface {
			role = "Interface"
		} else if sym.Kind == lsp.SymbolEnum {
			role = "Enum"
		} else if ts != nil && ts.IsTrait {
			role = "Trait"
		} else {
			if sym.IsFinal {
				prefix += "final "
			}
			if sym.IsAbstract {
				prefix += "abstract "
			}
			if ts != nil && ts.IsReadonly {
				prefix += "readonly "
			}
		}
		h.detail = prefix + strings.ToLower(role) + " " + sym.Name
		if ts != nil {
			if ts.EnumBacking != "" {
				h.detail += ": " + ts.EnumBacking
			}
			if ts.Parent != "" {
				parent := shortSymbol(ts.Parent)
				if strings.EqualFold(parent, sym.Name) {
					parent = "\\" + ts.Parent
				}
				h.detail += " extends " + parent
			}
			if len(ts.Interfaces) > 0 {
				join := " implements "
				if role == "Interface" {
					join = " extends "
				}
				h.detail += join + typeList(ts.Interfaces)
			}
			if len(ts.Traits) > 0 {
				h.traits = typeList(ts.Traits)
			}
		}
	case lsp.SymbolFunction:
		role = "Function"
		h.detail = strings.Replace(h.detail, "function "+sym.FQN+"(", "function "+sym.Name+"(", 1)
		if sym.IsBuiltin {
			owner = "Built-in"
		}
	case lsp.SymbolProperty:
		role = "Property"
		owner = shortSymbol(owner)
		if sym.Virtual {
			role = "Virtual property"
		} else {
			mods := sym.Visibility
			if sym.IsStatic {
				mods += " static"
			}
			if sym.IsReadonly {
				mods += " readonly"
			}
			h.detail = strings.TrimSpace(mods + " " + h.detail)
			if sym.IsPromoted {
				if ctor := idx.FindMethod(sym.Container, "__construct"); ctor != nil && h.summary == "" {
					h.summary = parameterDescription(ctor.Doc, sym.Name)
				}
			}
		}
	case lsp.SymbolConstant, lsp.SymbolEnumMember:
		role = "Constant"
		if sym.Kind == lsp.SymbolEnumMember {
			role = "Enum case"
			owner = shortSymbol(owner)
		}
		if sym.Visibility != "" {
			owner = shortSymbol(owner)
			h.detail = sym.Visibility + " " + h.detail
			if sym.IsFinal {
				h.detail = "final " + h.detail
			}
		}
	case lsp.SymbolMethod, lsp.SymbolConstructor:
		role = shortSymbol(owner)
		owner = ""
		if node != nil && node.Parent() != nil && node.Parent().Kind() == "scoped_call_expression" {
			if scope := node.Parent().ChildByFieldName("scope"); scope != nil && scope.Kind() == "name" {
				name := scope.Utf8Text(v.Src)
				if !strings.EqualFold(name, role) {
					role = name + " → " + role
				}
			}
		}
	}
	if sym.Initializer != "" {
		h.detail += " = " + sym.Initializer
	}
	var parts []string
	if role != "" {
		parts = append(parts, "**"+role+"**")
	}
	if owner != "" {
		parts = append(parts, codeLabel(owner))
	}
	return strings.Join(append(parts, "*phplsp*"), " · ")
}
