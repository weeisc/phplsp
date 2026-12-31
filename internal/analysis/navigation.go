package analysis

import (
	"strings"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

// Declaration prefers the contract implemented by a method. Ordinary names
// and locals have a single declaration at their definition.
func Declaration(v document.View, idx *index.Index, pos lsp.Position) []lsp.Location {
	sym, _ := resolveAtPosition(v, idx, pos)
	if sym == nil || sym.Kind != lsp.SymbolMethod || sym.Visibility == "private" || len(sym.Definitions) > 0 {
		return Definition(v, idx, pos)
	}
	owner := idx.FindType(sym.Container)
	if owner == nil || owner.Kind == lsp.SymbolInterface {
		return Definition(v, idx, pos)
	}
	var contracts, parents []lsp.Location
	seen := map[string]bool{}
	var visit func(*index.TypeSymbol)
	visit = func(t *index.TypeSymbol) {
		if t == nil || seen[t.FQN] {
			return
		}
		seen[t.FQN] = true
		if t != owner {
			if m := t.Methods[strings.ToLower(sym.Name)]; m != nil && m.Visibility != "private" && m.URI != "" && !m.Virtual && m.IsStatic == sym.IsStatic {
				loc := lsp.Location{URI: m.URI, Range: m.SelectionRange}
				if t.Kind == lsp.SymbolInterface {
					contracts = append(contracts, loc)
					return
				}
				if len(parents) == 0 {
					parents = append(parents, loc)
				}
			}
		}
		for _, name := range t.Interfaces {
			visit(idx.FindType(name))
		}
		if t.Parent != "" {
			visit(idx.FindType(t.Parent))
		}
	}
	visit(owner)
	if len(contracts) > 0 {
		return contracts
	}
	if len(parents) > 0 {
		return parents
	}
	return Definition(v, idx, pos)
}

func TypeDefinition(v document.View, idx *index.Index, pos lsp.Position) []lsp.Location {
	if v.Root == nil {
		return nil
	}
	node := nodeAtOffset(v.Root, uint(v.Lines.OffsetFromPosition(pos, v.Encoding)))
	if node == nil {
		return nil
	}
	sym, _ := resolveAtPosition(v, idx, pos)
	if isTypeSymbol(sym) {
		return Definition(v, idx, pos)
	}
	var typ string
	if variable := findAncestorKind(node, "variable_name"); variable != nil {
		typ = variableType(v, idx, variable)
	}
	if p := node.Parent(); p != nil {
		switch p.Kind() {
		case "member_call_expression", "nullsafe_member_call_expression", "scoped_call_expression", "member_access_expression", "nullsafe_member_access_expression", "function_call_expression":
			if fieldEqual(p, "name", node) || fieldEqual(p, "function", node) {
				sc := index.ParseFileScope(v.Root, v.Src, node.StartByte())
				typ = inferExprClass(p, v.Src, sc, enclosingClassFQN(node, v.Src, sc), idx)
			}
		}
	}
	if typ == "" && sym != nil {
		typ = sym.ObjectType
	}
	seen := map[lsp.Location]bool{}
	var out []lsp.Location
	for _, alt := range index.SplitType(typ, '|') {
		for _, part := range index.SplitType(alt, '&') {
			base, _, _ := strings.Cut(strings.TrimLeft(part, "?"), "<")
			if sym != nil {
				switch base {
				case "self", "static":
					base = sym.Container
				case "parent":
					if owner := idx.FindType(sym.Container); owner != nil {
						base = owner.Parent
					}
				}
			}
			if base == "" || index.ValueAtom(base) {
				continue
			}
			if t := idx.FindType(base); t != nil && t.URI != "" {
				loc := lsp.Location{URI: t.URI, Range: t.SelectionRange}
				if !seen[loc] {
					seen[loc] = true
					out = append(out, loc)
				}
			}
		}
	}
	return out
}

func SelectionRanges(v document.View, positions []lsp.Position) []*lsp.SelectionRange {
	out := make([]*lsp.SelectionRange, 0, len(positions))
	for _, p := range positions {
		var first, last *lsp.SelectionRange
		add := func(r lsp.Range) {
			if earlierPosition(p, r.Start) || earlierPosition(r.End, p) {
				return
			}
			if last != nil && (last.Range == r || earlierPosition(last.Range.Start, r.Start) || earlierPosition(r.End, last.Range.End)) {
				return
			}
			next := &lsp.SelectionRange{Range: r}
			if last == nil {
				first = next
			} else {
				last.Parent = next
			}
			last = next
		}
		if v.Root != nil {
			off := uint(v.Lines.OffsetFromPosition(p, v.Encoding))
			for n := nodeAtOffset(v.Root, off); n != nil; n = n.Parent() {
				switch n.Kind() {
				case "arguments", "formal_parameters", "compound_statement", "declaration_list", "array_creation_expression", "string", "encapsed_string":
					if n.EndByte() > n.StartByte()+2 && !n.HasError() {
						start, end := n.StartByte(), n.EndByte()
						if v.Src[start] == '(' || v.Src[start] == '{' || v.Src[start] == '[' || v.Src[start] == '\'' || v.Src[start] == '"' {
							add(v.Lines.RangeFromBytes(start+1, end-1, v.Encoding))
						}
					}
				}
				add(v.Lines.RangeFromNode(n, v.Encoding))
				if n.Kind() == "program" {
					break
				}
			}
		}
		if first == nil {
			add(lsp.Range{Start: p, End: p})
		}
		out = append(out, first)
	}
	return out
}
