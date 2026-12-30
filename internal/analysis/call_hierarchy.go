package analysis

import (
	"context"
	"os"
	"sort"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func CallHierarchy(ctx context.Context, idx *index.Index, item lsp.HierarchyItem, incoming bool, enc document.Encoding, open map[string][]byte) []lsp.CallEdge {
	out := []lsp.CallEdge{}
	target := hierarchyTarget(idx, item)
	if !isCallSymbol(target) || ctx.Err() != nil {
		return out
	}
	files := []string{target.URI}
	if incoming {
		name := target.Name
		if target.Kind == lsp.SymbolConstructor {
			name = target.Container[strings.LastIndexByte(target.Container, '\\')+1:]
		}
		files = idx.ReferenceCandidates(name)
		sort.Strings(files)
	}
	mgr, err := document.NewManager(enc)
	if err != nil {
		return out
	}
	defer mgr.CloseAll()
	groups := map[lsp.Location]int{}
	add := func(sym *index.Symbol, rng lsp.Range) {
		key := lsp.Location{URI: sym.URI, Range: sym.SelectionRange}
		i, ok := groups[key]
		if !ok {
			i = len(out)
			groups[key] = i
			node := hierarchyItem(sym)
			edge := lsp.CallEdge{}
			if incoming {
				edge.From = &node
			} else {
				edge.To = &node
			}
			out = append(out, edge)
		}
		out[i].FromRanges = append(out[i].FromRanges, rng)
	}
	for _, uri := range files {
		if ctx.Err() != nil {
			return nil
		}
		src, ok := open[document.NormalizeURI(uri)]
		if !ok {
			path, valid := config.URIToPath(uri)
			if !valid {
				continue
			}
			src, err = os.ReadFile(path)
			if err != nil {
				continue
			}
		}
		mgr.Open(uri, 1, string(src))
		mgr.WithDocument(uri, func(v document.View) {
			walkCalls(ctx, v, idx, target, incoming, add)
		})
		mgr.Close(uri)
	}
	return out
}

func walkCalls(ctx context.Context, v document.View, idx *index.Index, target *index.Symbol, incoming bool, add func(*index.Symbol, lsp.Range)) {
	declarations := map[lsp.Position]*index.Symbol{}
	for _, sym := range idx.EditorDeclarations(v.URI) {
		if isCallSymbol(sym) {
			declarations[sym.SelectionRange.Start] = sym
		}
	}
	var walk func(*tree_sitter.Node, *index.Symbol)
	walk = func(n *tree_sitter.Node, caller *index.Symbol) {
		if n == nil || ctx.Err() != nil {
			return
		}
		switch n.Kind() {
		case "function_definition", "method_declaration":
			name := n.ChildByFieldName("name")
			if name == nil {
				return
			}
			caller = declarations[v.Lines.PositionFromOffset(int(name.StartByte()), v.Encoding)]
			if caller == nil || !incoming && caller.FQN != target.FQN {
				return
			}
			walk(n.ChildByFieldName("body"), caller)
			return
		case "function_call_expression", "member_call_expression", "nullsafe_member_call_expression", "scoped_call_expression", "object_creation_expression":
			if caller != nil {
				if sym, name := calledDeclaration(v, idx, n, target, incoming); sym != nil {
					if incoming {
						sym = caller
					}
					add(sym, v.Lines.RangeFromNode(name, v.Encoding))
				}
			}
		}
		for i := uint(0); i < n.NamedChildCount(); i++ {
			walk(n.NamedChild(i), caller)
		}
	}
	walk(v.Root, nil)
}

func calledDeclaration(v document.View, idx *index.Index, n *tree_sitter.Node, target *index.Symbol, incoming bool) (*index.Symbol, *tree_sitter.Node) {
	if args := n.ChildByFieldName("arguments"); args != nil && args.NamedChildCount() == 1 && args.NamedChild(0).Kind() == "variadic_placeholder" {
		return nil, nil
	}
	var name *tree_sitter.Node
	switch n.Kind() {
	case "object_creation_expression":
		if incoming && target.Kind != lsp.SymbolConstructor {
			return nil, nil
		}
		name = n.NamedChild(0)
	case "function_call_expression":
		if incoming && target.Kind != lsp.SymbolFunction {
			return nil, nil
		}
		name = n.ChildByFieldName("function")
	default:
		name = n.ChildByFieldName("name")
		if incoming && (name == nil || !strings.EqualFold(name.Utf8Text(v.Src), target.Name)) {
			return nil, nil
		}
	}
	if name == nil || name.Kind() != "name" && name.Kind() != "qualified_name" {
		return nil, nil
	}
	sc := index.ParseFileScope(v.Root, v.Src, n.StartByte())
	sym := resolveCallSymbol(n, v.Src, sc, enclosingClassFQN(n, v.Src, sc), idx)
	if !isCallSymbol(sym) || incoming && (sym.Kind != target.Kind || sym.FQN != target.FQN) {
		return nil, nil
	}
	return sym, name
}
