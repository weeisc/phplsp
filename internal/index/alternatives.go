package index

import (
	"slices"
	"strings"

	"github.com/weeisc/phplsp/internal/lsp"
)

// Merge only known paths. Cap alternatives so nested expressions cannot
// expand without bound. Distinct Eloquent models share a builder interface.
func MergeTypes(types ...string) string {
	var names []string
	atoms := 0
	for _, typ := range types {
		for _, name := range SplitType(typ, '|') {
			if name == "" {
				return ""
			}
			if !slices.Contains(names, name) {
				atoms += 1 + strings.Count(name, "&")
				names = append(names, name)
			}
			if atoms > 24 {
				return ""
			}
		}
	}
	if len(names) > 1 {
		allBuilders := true
		for _, n := range names {
			if n != builder && !strings.HasPrefix(n, builder+"<") {
				allBuilders = false
				break
			}
		}
		if allBuilders {
			return builder
		}
	}
	return strings.Join(names, "|")
}

// Each alternative must supply the member. Within an intersection, any
// constituent can declare it. Keep distinct locations for F12 and rename.
func (idx *Index) commonMethod(classes []string, name string) *Symbol {
	return idx.compositeMember(classes, name, "method", "")
}

func (idx *Index) compositeMember(groups []string, name, kind, caller string) *Symbol {
	var out *Symbol
	var results, labels []string
	var locations []lsp.Location
	for _, group := range groups {
		var types []string
		for _, class := range SplitType(group, '&') {
			var m *Symbol
			switch kind {
			case "method":
				m = idx.laravelMethod(class, name)
			case "property":
				m = idx.FindProperty(class, name)
			case "const":
				m = idx.FindClassConst(class, name)
			}
			if m == nil || m.Visibility != "public" && !idx.traitCanAccess(caller, class, m) {
				continue
			}
			if out == nil {
				copy := *m
				out = &copy
			}
			out.IsStatic = out.IsStatic && m.IsStatic
			typ := m.ObjectType
			switch typ {
			case "self":
				typ = m.Container
			case "static":
				typ = group
			case "parent":
				typ = ""
			}
			if !slices.Contains(types, typ) {
				types = append(types, typ)
			}
			loc := lsp.Location{URI: m.URI, Range: m.SelectionRange}
			if !slices.Contains(locations, loc) {
				locations = append(locations, loc)
				labels = append(labels, m.Container+"::"+m.Detail)
			}
		}
		if len(types) == 0 {
			return nil
		}
		result := types[0]
		if len(types) > 1 {
			result = strings.Join(types, "&")
			if strings.ContainsAny(result, "|<") || slices.Contains(types, "") {
				result = ""
			}
		}
		results = append(results, result)
	}
	if out == nil {
		return nil
	}
	out.Factory = nil
	out.ClassColumns = nil
	out.ObjectType = MergeTypes(results...)
	if len(locations) > 1 {
		out.Virtual = true
		out.FQN = strings.Join(groups, "|") + "::" + name
		out.Detail = strings.Join(labels, "\n")
		out.Doc = ""
		out.Params = nil
		out.NativeType = ""
		out.Generic = nil
		for _, loc := range locations {
			if loc.URI != "" {
				out.Definitions = append(out.Definitions, loc)
			}
		}
	}
	return out
}

// Collect each constituent once instead of looking up every candidate in
// every class. This also includes Laravel's forwarded and virtual members.
func (idx *Index) compositeMembers(receiver, caller string, static bool) (methods, props, consts []*Symbol) {
	groups := SplitType(receiver, '|')
	type candidate struct {
		sym  *Symbol
		last int
	}
	sets := [3]map[string]candidate{{}, {}, {}}
	for i, group := range groups {
		for _, class := range SplitType(group, '&') {
			ms, ps, cs := idx.CallableMembers(class, caller, static)
			for k, list := range [][]*Symbol{ms, ps, cs} {
				for _, m := range list {
					if m == nil {
						continue
					}
					key := m.Name
					if k == 0 {
						key = strings.ToLower(key)
					}
					prev, exists := sets[k][key]
					if !exists && i == 0 {
						sets[k][key] = candidate{m, 0}
						continue
					}
					if !exists || prev.last < i-1 {
						continue
					}
					if prev.sym.FQN != m.FQN || prev.sym.IsStatic != m.IsStatic {
						copy := *prev.sym
						copy.IsStatic = copy.IsStatic && m.IsStatic
						copy.Params = nil
						prev.sym = &copy
					}
					prev.last = i
					sets[k][key] = prev
				}
			}
		}
	}
	for i, dest := range []*[]*Symbol{&methods, &props, &consts} {
		for _, c := range sets[i] {
			if c.last == len(groups)-1 {
				*dest = append(*dest, c.sym)
			}
		}
	}
	return
}

// A trait method executes in the scope of each composing class. Never grant
// that class's visibility to callers outside the trait.
func (idx *Index) traitHost(caller, class string) bool {
	if caller == "" || class == "" || caller == class {
		return false
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	target := idx.typesByFQN[strings.ToLower(class)]
	if target == nil {
		return false
	}
	seen := map[*TypeSymbol]bool{}
	var uses func(*TypeSymbol) bool
	uses = func(t *TypeSymbol) bool {
		if t == nil || seen[t] {
			return false
		}
		seen[t] = true
		for _, trait := range t.Traits {
			if strings.EqualFold(caller, trait) || uses(idx.typesByFQN[strings.ToLower(trait)]) {
				return true
			}
		}
		return false
	}
	return uses(target)
}

func (idx *Index) traitCanAccess(caller, class string, m *Symbol) bool {
	if !idx.traitHost(caller, class) {
		return false
	}
	if strings.EqualFold(m.Container, class) || idx.traitHost(m.Container, class) {
		return true
	}
	return m.Visibility == "protected" && idx.derivesFrom(class, m.Container)
}

// Resolve self and $this inside a trait against the classes that compose it.
func (idx *Index) TraitReceiver(class string) string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if len(idx.traitUsers[strings.ToLower(class)]) == 0 {
		return class
	}
	var classes []string
	seen := map[*TypeSymbol]bool{}
	stack := []string{class}
	for len(stack) > 0 {
		name := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for ts := range idx.traitUsers[strings.ToLower(name)] {
			if seen[ts] {
				continue
			}
			seen[ts] = true
			if ts.IsTrait {
				stack = append(stack, ts.FQN)
			} else {
				classes = append(classes, ts.FQN)
			}
			// Bound per-keystroke work, never infer from a partial set of hosts.
			if len(classes) > 96 {
				return class
			}
		}
	}
	if len(classes) == 0 {
		return class
	}
	slices.Sort(classes)
	return strings.Join(classes, "|")
}

// GuardedImplementations finds concrete declarations behind a positive
// method_exists check without scanning unrelated project files.
func (idx *Index) GuardedImplementations(iface, method string) string {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	contract := idx.typesByFQN[strings.ToLower(iface)]
	key := strings.ToLower(method)
	if contract == nil || contract.Kind != lsp.SymbolInterface || contract.Methods[key] != nil {
		return ""
	}
	var classes []string
	for file := range idx.byName[nameKey(method)] {
		for _, ts := range idx.files[file].Types {
			m := ts.Methods[key]
			if m == nil || m.Visibility != "public" || ts.IsAbstract {
				continue
			}
			for _, base := range ts.Interfaces {
				if strings.EqualFold(base, iface) {
					classes = append(classes, ts.FQN)
				}
			}
		}
	}
	slices.Sort(classes)
	return MergeTypes(classes...)
}

// HasChildMethod checks late-static dispatch without resolving unrelated files.
func (idx *Index) HasChildMethod(class, method string) bool {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	key := strings.ToLower(method)
	for file := range idx.byName[nameKey(method)] {
		for _, ts := range idx.files[file].Types {
			if ts.Methods[key] == nil {
				continue
			}
			for depth := 0; ts != nil && ts.Parent != "" && depth < 64; depth++ {
				if strings.EqualFold(ts.Parent, class) {
					return true
				}
				ts = idx.typesByFQN[strings.ToLower(ts.Parent)]
			}
		}
	}
	return false
}
