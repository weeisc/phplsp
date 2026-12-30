package analysis

import (
	"fmt"
	"strings"

	"github.com/weeisc/phplsp/internal/index"
)

// A trait's self and parent refer to the importing class.
type declaredMethod struct {
	*index.Symbol
	owner *index.TypeSymbol
}

func requiredParams(params []index.ParamInfo) int {
	for i := len(params) - 1; i >= 0; i-- {
		if !params[i].Optional && !params[i].Variadic {
			return i + 1
		}
	}
	return 0
}

func parameterAt(params []index.ParamInfo, i int) *index.ParamInfo {
	if i < len(params) {
		return &params[i]
	}
	if n := len(params); n > 0 && params[n-1].Variadic {
		return &params[n-1]
	}
	return nil
}

// Substitutability is independent of strict_types and scalar coercion.
// Report one actionable reason per method instead of cascading mismatches.
func overrideReason(idx *index.Index, sub, base declaredMethod, traitRequirement bool) string {
	if sub.IsStatic != base.IsStatic {
		return "static and instance methods cannot override one another"
	}
	if !traitRequirement && sub.Visibility != base.Visibility && (base.Visibility == "public" || sub.Visibility == "private") {
		return "cannot reduce " + base.Visibility + " visibility to " + sub.Visibility
	}
	if sub.IsAbstract && !base.IsAbstract {
		return "cannot make a concrete method abstract"
	}
	if base.ReturnsReference && !sub.ReturnsReference {
		return "return by reference is required"
	}
	if requiredParams(sub.Params) > requiredParams(base.Params) {
		return "cannot require more arguments"
	}
	for i := 0; i < max(len(sub.Params), len(base.Params)); i++ {
		p := parameterAt(base.Params, i)
		if p == nil {
			break
		}
		q := parameterAt(sub.Params, i)
		if q == nil {
			return fmt.Sprintf("missing parameter #%d ($%s)", i+1, p.Name)
		}
		if p.ByReference != q.ByReference {
			return fmt.Sprintf("parameter #%d must preserve pass-by-reference mode", i+1)
		}
		if !signatureSubtype(idx, p.NativeType, base.owner, q.NativeType, sub.owner) {
			return fmt.Sprintf("parameter #%d ($%s) of type %s must accept %s", i+1, q.Name, q.NativeType, signatureType(p.NativeType))
		}
	}
	if n := len(base.Params); n > 0 && base.Params[n-1].Variadic && (len(sub.Params) == 0 || !sub.Params[len(sub.Params)-1].Variadic) {
		return "must accept variadic arguments"
	}
	// Internal PHP 8 tentative return types are not mandatory declarations.
	if !base.IsBuiltin && base.NativeType != "" {
		if sub.NativeType == "" {
			return "missing return type compatible with " + base.NativeType
		}
		if !signatureSubtype(idx, sub.NativeType, sub.owner, base.NativeType, base.owner) {
			return fmt.Sprintf("return type %s must be a subtype of %s", sub.NativeType, base.NativeType)
		}
	}
	return ""
}

func signatureType(typ string) string {
	if typ == "" {
		return "mixed"
	}
	return typ
}

// PHP native types are unions of intersections. Every possible source branch
// has to imply at least one target branch, including all its conjuncts.
func signatureSubtype(idx *index.Index, src string, from *index.TypeSymbol, dst string, to *index.TypeSymbol) bool {
	src, dst = signatureType(src), signatureType(dst)
	if src == dst && from == to {
		return true
	}
	for _, a := range strings.Split(src, "|") {
		if a == "iterable" {
			if !signatureSubtype(idx, "array|\\Traversable", from, dst, to) {
				return false
			}
			continue
		}
		accepted := false
		for _, b := range strings.Split(dst, "|") {
			matches := true
			for _, want := range strings.Split(b, "&") {
				implied := false
				for _, have := range strings.Split(a, "&") {
					if atomSubtype(idx, have, from, want, to) {
						implied = true
						break
					}
				}
				if !implied {
					matches = false
					break
				}
			}
			if matches {
				accepted = true
				break
			}
		}
		if !accepted {
			return false
		}
	}
	return true
}

func signatureClass(typ string, owner *index.TypeSymbol) string {
	switch typ {
	case "self", "static":
		return "\\" + owner.FQN
	case "parent":
		return "\\" + owner.Parent
	}
	return typ
}

func atomSubtype(idx *index.Index, src string, from *index.TypeSymbol, dst string, to *index.TypeSymbol) bool {
	if src == "never" || dst == "mixed" && src != "void" {
		return true
	}
	if dst == "static" {
		return src == "static"
	}
	src, dst = signatureClass(src, from), signatureClass(dst, to)
	if strings.EqualFold(src, dst) {
		return true
	}
	switch dst {
	case "bool":
		return src == "true" || src == "false"
	case "object":
		return strings.HasPrefix(src, "\\")
	case "iterable":
		if src == "array" {
			return true
		}
		dst = "\\Traversable"
	}
	if !strings.HasPrefix(src, "\\") || !strings.HasPrefix(dst, "\\") {
		return false
	}
	return mayDerive(idx, src[1:], dst[1:], map[string]bool{})
}

// Unknown vendor types and incomplete hierarchies cannot prove a mismatch.
func mayDerive(idx *index.Index, src, dst string, seen map[string]bool) bool {
	if strings.EqualFold(src, dst) {
		return true
	}
	if dst == "Traversable" && (strings.EqualFold(src, "Iterator") || strings.EqualFold(src, "IteratorAggregate")) {
		return true
	}
	if seen[src] {
		return false
	}
	seen[src] = true
	t := idx.FindType(src)
	if t == nil || t.Incomplete || idx.FindType(dst) == nil {
		return true
	}
	if t.IsEnum && (strings.EqualFold(dst, "UnitEnum") || t.IsBackedEnum && strings.EqualFold(dst, "BackedEnum")) {
		return true
	}
	if strings.EqualFold(dst, "Stringable") && t.Methods["__tostring"] != nil {
		return true
	}
	if t.Parent != "" && mayDerive(idx, t.Parent, dst, seen) {
		return true
	}
	for _, i := range t.Interfaces {
		if mayDerive(idx, i, dst, seen) {
			return true
		}
	}
	return false
}
