package analysis

import (
	"bytes"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/index"
)

// ShapeKey excludes union delimiters. An unknown alternative invalidates the
// whole set: choosing just the known keys would offer unsafe members.
func (r *typeResolver) keys(n *tree_sitter.Node, depth int) string {
	if n == nil || depth > 40 || r.remaining <= 0 {
		return ""
	}
	if key := literalKey(n, r.src); key != "" {
		return key
	}
	r.remaining--
	switch n.Kind() {
	case "parenthesized_expression":
		return r.keys(n.NamedChild(0), depth+1)
	case "class_constant_access_expression":
		if n.NamedChildCount() == 2 {
			class := resolveScopeClass(n.NamedChild(0), r.src, r.scope, r.class, r.idx)
			if sym := r.idx.FindClassConst(class, n.NamedChild(1).Utf8Text(r.src)); sym != nil {
				return sym.LiteralKey
			}
		}
	case "conditional_expression":
		return index.MergeTypes(r.keys(n.ChildByFieldName("body"), depth+1), r.keys(n.ChildByFieldName("alternative"), depth+1))
	case "match_expression":
		var keys []string
		if b := n.ChildByFieldName("body"); b != nil {
			for i := uint(0); i < b.NamedChildCount(); i++ {
				arm := b.NamedChild(i)
				if arm.Kind() == "comment" {
					continue
				}
				value := arm.ChildByFieldName("return_expression")
				if value != nil && value.Kind() == "throw_expression" {
					continue
				}
				keys = append(keys, r.keys(value, depth+1))
			}
		}
		return index.MergeTypes(keys...)
	case "variable_name":
		name := n.Utf8Text(r.src)
		var alternatives []string
		for cur := n; cur != nil && !isCallable(cur); cur = cur.Parent() {
			if cur.Kind() == "foreach_statement" && includesNode(cur.ChildByFieldName("body"), n) {
				if pair := findFirstNamedChild(cur, "pair"); pair != nil && pair.NamedChildCount() > 0 && pair.NamedChild(0).Utf8Text(r.src) == name {
					return ""
				}
			}
			if b := cur.Parent(); b == nil || b.Kind() != "compound_statement" && b.Kind() != "program" {
				continue
			}
			for s := cur.PrevNamedSibling(); s != nil; s = s.PrevNamedSibling() {
				if !bytes.Contains(r.src[s.StartByte():s.EndByte()], []byte(name)) {
					continue
				}
				if s.Kind() == "unset_statement" {
					return ""
				}
				v := r.branchWrites(s, name, depth+1, r.keys)
				if !v.written {
					continue
				}
				if v.typ == "" {
					return ""
				}
				alternatives = append(alternatives, v.typ)
				if !v.prior {
					return index.MergeTypes(alternatives...)
				}
			}
		}
	}
	return ""
}

func (r *typeResolver) singleKey(n *tree_sitter.Node) string {
	key := r.keys(n, 0)
	if strings.Contains(key, "|") {
		return ""
	}
	return key
}

func knownOffsetType(typ, keys string) string {
	fields := index.CommonFields(typ)
	var values []string
	for _, key := range strings.Split(keys, "|") {
		var value string
		for _, field := range fields {
			if field.Key == key {
				value = field.Type
				break
			}
		}
		if value == "" {
			return ""
		}
		values = append(values, value)
	}
	return index.MergeTypes(values...)
}
