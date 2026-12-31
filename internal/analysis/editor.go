package analysis

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func earlierPosition(a, b lsp.Position) bool {
	return a.Line < b.Line || a.Line == b.Line && a.Character < b.Character
}

func CodeLenses(v document.View, idx *index.Index) []lsp.CodeLens {
	out := []lsp.CodeLens{}
	if v.Root == nil {
		return out
	}
	for _, sym := range idx.EditorDeclarations(v.URI) {
		if sym.SelectionRange.Start.Line != sym.SelectionRange.End.Line {
			continue
		}
		lens := lsp.CodeLens{Range: sym.SelectionRange, Data: lsp.LensData{URI: v.URI, Version: v.Version, Kind: "references"}}
		if sym.Kind != lsp.SymbolConstructor {
			out = append(out, lens)
		}
		if sym.IsAbstract || sym.Kind == lsp.SymbolInterface {
			lens.Data.Kind = "implementation"
			out = append(out, lens)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return earlierPosition(out[i].Range.Start, out[j].Range.Start) })
	return out
}

// Only visible lenses are resolved. Defer common names to an explicit
// search rather than publishing partial counts or monopolizing query slots.
func ResolveLens(ctx context.Context, lens lsp.CodeLens, v document.View, idx *index.Index, open map[string][]byte) lsp.CodeLens {
	lens.Command = nil
	if v.Root == nil || v.Version != lens.Data.Version || ctx.Err() != nil {
		return lens
	}
	pos := lens.Range.Start
	sym, _ := resolveAtPosition(v, idx, pos)
	if sym == nil || sym.SelectionRange != lens.Range || document.NormalizeURI(sym.URI) != document.NormalizeURI(v.URI) {
		return lens
	}
	var locations []lsp.Location
	title := "查找引用"
	switch lens.Data.Kind {
	case "implementation":
		locations = Implementations(ctx, v, idx, pos)
		title = fmt.Sprintf("%d 个实现", len(locations))
	case "references":
		candidates := idx.ReferenceCandidates
		limit := 300 * time.Millisecond
		if sym.Kind == lsp.SymbolMethod {
			// Resolving receivers may load dependencies during a cold start.
			limit = 600 * time.Millisecond
			candidates = idx.MemberCandidates
		}
		if len(candidates(sym.Name)) <= 64 {
			budget, cancel := context.WithTimeout(ctx, limit)
			defer cancel()
			matches := ReferencesContext(budget, v, idx, pos, false, open)
			if budget.Err() == nil {
				locations = matches
				title = fmt.Sprintf("%d 处引用", len(locations))
			}
		}
	default:
		return lens
	}
	if ctx.Err() == nil {
		lens.Command = &lsp.Command{Title: title, Command: "phplsp.showLocations", Arguments: []any{v.URI, pos, locations}}
	}
	return lens
}

func hierarchyItem(s *index.Symbol) lsp.HierarchyItem {
	return lsp.HierarchyItem{Name: s.Name, Kind: s.Kind, URI: s.URI, Range: s.Range, SelectionRange: s.SelectionRange, Detail: s.Container}
}

func isTypeSymbol(s *index.Symbol) bool {
	return s != nil && (s.Kind == lsp.SymbolClass || s.Kind == lsp.SymbolInterface || s.Kind == lsp.SymbolEnum)
}

func isCallSymbol(s *index.Symbol) bool {
	return s != nil && (s.Kind == lsp.SymbolMethod || s.Kind == lsp.SymbolFunction || s.Kind == lsp.SymbolConstructor) && s.URI != "" && !s.Virtual && !s.IsBuiltin
}

func PrepareHierarchy(v document.View, idx *index.Index, pos lsp.Position, types bool) []lsp.HierarchyItem {
	if v.Root == nil {
		return nil
	}
	sym, _ := resolveAtPosition(v, idx, pos)
	node := nodeAtOffset(v.Root, uint(v.Lines.OffsetFromPosition(pos, v.Encoding)))
	if types && !isTypeSymbol(sym) {
		var typ string
		if variable := findAncestorKind(node, "variable_name"); variable != nil {
			typ = variableType(v, idx, variable)
		} else if sym != nil {
			typ = sym.ObjectType
		}
		base, _, _ := strings.Cut(strings.TrimSuffix(typ, "|null"), "<")
		if t := idx.FindType(base); t != nil {
			sym = &t.Symbol
		}
	}
	if !types && isTypeSymbol(sym) && findAncestorKind(node, "object_creation_expression") != nil {
		sym = idx.FindMethod(sym.FQN, "__construct")
	}
	if sym == nil || sym.URI == "" || (types && !isTypeSymbol(sym)) || (!types && !isCallSymbol(sym)) {
		return nil
	}
	return []lsp.HierarchyItem{hierarchyItem(sym)}
}

// Use the indexed declaration as the authority for a round-tripped item.
// A stale item or arbitrary URI cannot trigger an unrelated disk read.
func hierarchyTarget(idx *index.Index, item lsp.HierarchyItem) *index.Symbol {
	for _, sym := range idx.EditorDeclarations(item.URI) {
		if sym.SelectionRange == item.SelectionRange && sym.Kind == item.Kind && sym.Name == item.Name {
			return sym
		}
	}
	return nil
}

func TypeHierarchy(ctx context.Context, idx *index.Index, item lsp.HierarchyItem, sub bool) []lsp.HierarchyItem {
	out := []lsp.HierarchyItem{}
	sym := hierarchyTarget(idx, item)
	if !isTypeSymbol(sym) {
		return out
	}
	seen := map[string]bool{strings.ToLower(sym.FQN): true}
	add := func(t *index.TypeSymbol) {
		if t == nil || t.URI == "" || seen[strings.ToLower(t.FQN)] {
			return
		}
		seen[strings.ToLower(t.FQN)] = true
		out = append(out, hierarchyItem(&t.Symbol))
	}
	if sub {
		idx.LoadImplementationCandidates(ctx, sym.FQN)
		for _, t := range idx.AllTypes() {
			if ctx.Err() != nil {
				return nil
			}
			for _, base := range bases(t) {
				if strings.EqualFold(base, sym.FQN) {
					add(t)
					break
				}
			}
		}
	} else if t := idx.FindType(sym.FQN); t != nil {
		for _, base := range bases(t) {
			if ctx.Err() != nil {
				return nil
			}
			add(idx.FindType(base))
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Detail+"\\"+out[i].Name < out[j].Detail+"\\"+out[j].Name })
	return out
}
