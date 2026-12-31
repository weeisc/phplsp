package analysis

import (
	"context"
	"sort"
	"strings"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func bases(ts *index.TypeSymbol) []string {
	names := append([]string{}, ts.Interfaces...)
	names = append(names, ts.Traits...)
	if ts.Parent != "" {
		names = append(names, ts.Parent)
	}
	return names
}

func Implementations(ctx context.Context, v document.View, idx *index.Index, pos lsp.Position) []lsp.Location {
	out := make([]lsp.Location, 0)
	sym, _ := resolveAtPosition(v, idx, pos)
	if sym == nil {
		return out
	}
	root := sym.FQN
	switch sym.Kind {
	case lsp.SymbolMethod, lsp.SymbolConstructor:
		if sym.Visibility == "private" {
			return out
		}
		root = sym.Container
	case lsp.SymbolClass, lsp.SymbolInterface, lsp.SymbolEnum:
	default:
		return out
	}
	idx.LoadImplementationCandidates(ctx, root)
	children := make(map[string][]*index.TypeSymbol)
	for _, ts := range idx.AllTypes() {
		if ctx.Err() != nil {
			return nil
		}
		for _, base := range bases(ts) {
			key := strings.ToLower(base)
			children[key] = append(children[key], ts)
		}
	}
	queue := []string{strings.ToLower(root)}
	seen := map[string]bool{queue[0]: true}
	locations := map[lsp.Location]bool{}
	for len(queue) > 0 {
		if ctx.Err() != nil {
			return nil
		}
		parent := queue[0]
		queue = queue[1:]
		for _, ts := range children[parent] {
			key := strings.ToLower(ts.FQN)
			if seen[key] {
				continue
			}
			seen[key] = true
			queue = append(queue, key)
			if ts.IsTrait || ts.IsAbstract {
				continue
			}
			target := &ts.Symbol
			if sym.Kind == lsp.SymbolMethod || sym.Kind == lsp.SymbolConstructor {
				target = idx.FindMethod(ts.FQN, sym.Name)
				if target == nil || target.IsAbstract || target.FQN == sym.FQN || target.Visibility == "private" {
					continue
				}
			}
			loc := lsp.Location{URI: target.URI, Range: target.SelectionRange}
			if loc.URI != "" && !locations[loc] {
				locations[loc] = true
				out = append(out, loc)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].URI != out[j].URI {
			return out[i].URI < out[j].URI
		}
		a, b := out[i].Range.Start, out[j].Range.Start
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Character < b.Character
	})
	return out
}

// Connect only methods sharing an inherited declaration. Siblings with no
// common contract may independently use the same method name.
func methodFamily(ctx context.Context, idx *index.Index, sym *index.Symbol) map[string]*index.Symbol {
	family := map[string]*index.Symbol{sym.FQN: sym}
	if sym.Visibility == "private" {
		return family
	}
	edges := map[string][]*index.Symbol{}
	for _, ts := range idx.AllTypes() {
		if ctx.Err() != nil {
			return nil
		}
		parents := bases(ts)
		if len(parents) == 0 {
			continue
		}
		own := ts.Methods[strings.ToLower(sym.Name)]
		if own == nil && len(parents) < 2 {
			continue
		}
		if own == nil {
			own = idx.FindMethod(ts.FQN, sym.Name)
		}
		if own == nil || own.Visibility == "private" {
			continue
		}
		for _, base := range parents {
			parent := idx.FindMethod(base, sym.Name)
			if parent == nil || parent.Visibility == "private" || parent.FQN == own.FQN {
				continue
			}
			edges[own.FQN] = append(edges[own.FQN], parent)
			edges[parent.FQN] = append(edges[parent.FQN], own)
		}
	}
	queue := []string{sym.FQN}
	for len(queue) > 0 {
		key := queue[0]
		queue = queue[1:]
		for _, m := range edges[key] {
			if family[m.FQN] == nil {
				family[m.FQN] = m
				queue = append(queue, m.FQN)
			}
		}
	}
	return family
}
