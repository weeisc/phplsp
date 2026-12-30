package analysis

import (
	"fmt"
	"slices"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

// Keep contracts separate from implementations. FindMethod also resolves
// @method, Laravel forwarding and interface declarations for editor features;
// none of these provides an implementation to the PHP runtime.
type methodContract struct {
	declaredMethod
	direct           bool
	traitRequirement bool
}

type hierarchy struct {
	idx                   *index.Index
	root                  *index.TypeSymbol
	methods               map[string]declaredMethod
	contracts             map[string][]methodContract
	uncertain             map[string]bool
	incomplete            bool
	unknownImplementation bool
}

func newHierarchy(idx *index.Index, t *index.TypeSymbol) hierarchy {
	h := hierarchy{idx: idx, root: t, methods: map[string]declaredMethod{}, contracts: map[string][]methodContract{}, uncertain: map[string]bool{}}
	if !t.IsTrait {
		h.collect()
	}
	return h
}

func (h *hierarchy) collect() {
	parents := map[*index.TypeSymbol]bool{}
	interfaces := map[string]bool{}
	for owner := h.root; owner != nil; {
		if parents[owner] || owner.Incomplete {
			h.unresolved(true)
			return
		}
		parents[owner] = true
		if owner.IsBuiltin {
			h.incomplete = true
		}
		for key, m := range owner.Methods {
			if m.Virtual {
				continue
			}
			method := declaredMethod{m, owner}
			if owner != h.root && (m.Visibility != "private" || key == "__construct" && m.IsFinal) {
				h.contracts[key] = append(h.contracts[key], methodContract{declaredMethod: method})
			}
			if h.methods[key].Symbol == nil {
				h.methods[key] = method
			}
		}
		h.traits(owner, owner, map[string]bool{})
		for _, name := range owner.Interfaces {
			h.addInterface(name, owner == h.root, interfaces)
		}
		if owner.Parent == "" {
			break
		}
		owner = h.idx.FindType(owner.Parent)
		if owner == nil {
			h.unresolved(true)
		}
	}
}

func (h *hierarchy) unresolved(implementation bool) {
	h.incomplete = true
	if implementation {
		h.unknownImplementation = true
	}
}

func (h *hierarchy) addInterface(name string, direct bool, seen map[string]bool) {
	key := strings.ToLower(name)
	if seen[key] {
		return
	}
	seen[key] = true
	t := h.idx.FindType(name)
	if t == nil || t.Incomplete || t.Kind != lsp.SymbolInterface {
		h.unresolved(false)
		return
	}
	if t.IsBuiltin && len(t.Methods) == 0 {
		h.incomplete = true
	}
	for k, m := range t.Methods {
		if !m.Virtual {
			h.contracts[k] = append(h.contracts[k], methodContract{declaredMethod: declaredMethod{m, t}, direct: direct})
		}
	}
	for _, base := range t.Interfaces {
		h.addInterface(base, direct, seen)
	}
}

func (h *hierarchy) traits(t, owner *index.TypeSymbol, seen map[string]bool) {
	for key := range t.TraitAliases {
		if owner.Methods[key] == nil {
			h.uncertain[key] = true
		}
	}
	for _, name := range t.Traits {
		if seen[name] {
			continue
		}
		seen[name] = true
		tr := h.idx.FindType(name)
		if tr == nil || !tr.IsTrait || tr.Incomplete {
			h.unresolved(true)
			continue
		}
		for key, m := range tr.Methods {
			if m.Virtual {
				continue
			}
			if visibility := t.TraitVisibility[key]; visibility != "" {
				copy := *m
				copy.Visibility = visibility
				m = &copy
			}
			method := declaredMethod{m, owner}
			if m.IsAbstract {
				// A satisfied private trait requirement belongs to its importing
				// class. It does not impose a signature on that class's children.
				if own := owner.Methods[key]; owner != h.root && own != nil && !own.IsAbstract && !own.Virtual {
					continue
				}
				h.contracts[key] = append(h.contracts[key], methodContract{method, owner == h.root, true})
				continue
			}
			if own := owner.Methods[key]; own != nil && !own.Virtual {
				continue
			}
			if old := h.methods[key]; old.Symbol == nil {
				h.methods[key] = method
			} else if old.owner == owner && old.Symbol != m {
				// Multiple contributing traits may select a method with insteadof.
				h.uncertain[key] = true
			}
			if owner != h.root && m.Visibility != "private" {
				h.contracts[key] = append(h.contracts[key], methodContract{declaredMethod: method})
			}
		}
		h.traits(tr, owner, seen)
	}
}

func inheritanceError(at lsp.Range, code, msg string) lsp.Diagnostic {
	return lsp.Diagnostic{Range: at, Source: "phplsp", Severity: lsp.SeverityError, Code: "php-" + code, Message: msg}
}

func checkInheritanceMethods(n *tree_sitter.Node, v document.View, idx *index.Index, sc *index.FileScope, class string, out *[]lsp.Diagnostic) {
	t := idx.FindType(class)
	if t == nil || t.Incomplete || t.URI != v.URI || t.Range != v.Lines.RangeFromNode(n, v.Encoding) {
		return
	}
	h := newHierarchy(idx, t)
	if body := n.ChildByFieldName("body"); body != nil {
		for i := uint(0); i < body.NamedChildCount(); i++ {
			m := body.NamedChild(i)
			if m.Kind() != "method_declaration" {
				continue
			}
			name := m.ChildByFieldName("name")
			if name == nil {
				continue
			}
			key := strings.ToLower(name.Utf8Text(v.Src))
			if sym := t.Methods[key]; sym != nil {
				if reason := invalidMethod(t, sym, m.ChildByFieldName("body") != nil); reason != "" {
					*out = append(*out, inheritanceError(sym.SelectionRange, "abstract-method-invalid", sym.FQN+"(): "+reason))
					h.uncertain[key] = true
					continue
				}
			}
			if !t.IsTrait && !h.incomplete && !h.uncertain[key] && (key == "__construct" || len(h.contracts[key]) == 0) && sc.HasAttribute(m, v.Src, "Override") {
				msg := fmt.Sprintf("Method %s::%s() has #[Override] but no matching inherited method", class, name.Utf8Text(v.Src))
				*out = append(*out, inheritanceError(v.Lines.RangeFromNode(name, v.Encoding), "override-missing", msg))
			}
		}
	}
	keys := make([]string, 0, len(h.contracts))
	for key := range h.contracts {
		keys = append(keys, key)
	}
	for key, m := range h.methods {
		if m.IsAbstract && h.contracts[key] == nil {
			keys = append(keys, key)
		}
	}
	slices.Sort(keys)
	for _, key := range keys {
		if h.uncertain[key] {
			continue
		}
		sub := h.methods[key]
		at := t.SelectionRange
		if sub.Symbol != nil && sub.Container == class {
			at = sub.SelectionRange
		}
		localAbstract := sub.Symbol != nil && sub.IsAbstract && sub.owner == t
		if !t.IsAbstract && (localAbstract || !h.unknownImplementation && (sub.Symbol == nil || sub.IsAbstract)) {
			var required *index.Symbol
			if sub.Symbol != nil {
				required = sub.Symbol
			} else {
				required = h.contracts[key][0].Symbol
			}
			msg := fmt.Sprintf("%s must implement %s()", class, required.FQN)
			*out = append(*out, inheritanceError(at, "abstract-method-missing", msg))
			continue
		}
		if sub.Symbol == nil {
			continue
		}
		for _, base := range h.contracts[key] {
			if sub.Symbol == base.Symbol || sub.owner != t && !base.direct {
				continue
			}
			if base.IsFinal {
				*out = append(*out, inheritanceError(at, "override-final", "Cannot override final method "+base.FQN+"()"))
				break
			}
			if key == "__construct" && !base.IsAbstract {
				continue
			}
			if reason := overrideReason(idx, sub, base.declaredMethod, base.traitRequirement); reason != "" {
				msg := fmt.Sprintf("%s() is incompatible with %s(): %s", sub.FQN, base.FQN, reason)
				*out = append(*out, inheritanceError(at, "override-incompatible", msg))
				break
			}
		}
	}
}

func checkInstantiation(n *tree_sitter.Node, v document.View, idx *index.Index, sc *index.FileScope, class string, out *[]lsp.Diagnostic) {
	if n.HasError() {
		return
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		name := n.NamedChild(i)
		if name.Kind() == "comment" {
			continue
		}
		if name.Kind() != "name" && name.Kind() != "qualified_name" && name.Kind() != "relative_scope" {
			return
		}
		if strings.EqualFold(name.Utf8Text(v.Src), "static") {
			return
		}
		cls := resolveScopeClass(name, v.Src, sc, class, idx)
		if t := idx.FindType(cls); t != nil && !t.Incomplete && (t.IsAbstract || t.Kind == lsp.SymbolInterface || t.IsTrait) {
			*out = append(*out, inheritanceError(v.Lines.RangeFromNode(name, v.Encoding), "abstract-instantiation", "Cannot instantiate "+t.FQN+" directly"))
		}
		return
	}
}

func invalidMethod(owner *index.TypeSymbol, m *index.Symbol, hasBody bool) string {
	switch {
	case owner.Kind == lsp.SymbolInterface && m.Visibility != "public":
		return "interface methods must be public"
	case m.IsAbstract && m.IsFinal:
		return "an abstract method cannot be final"
	case m.IsAbstract && m.Visibility == "private" && !owner.IsTrait:
		return "an abstract class method cannot be private"
	case m.IsAbstract && hasBody:
		return "an abstract method cannot have a body"
	case !m.IsAbstract && !hasBody:
		return "a method without a body must be declared abstract"
	}
	return ""
}
