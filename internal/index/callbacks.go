package index

import (
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// Summarize arguments supplied to callable parameters in the declaring file.
// This also handles a direct wrapper returning self::inner(..., $callback).
func (ts *TypeSymbol) inferCallbacks(body *tree_sitter.Node, src []byte, sc *FileScope) {
	type link struct{ from, to *ParamInfo }
	var wrappers []link
	for i := uint(0); i < body.NamedChildCount(); i++ {
		fn := body.NamedChild(i)
		if fn.Kind() != "method_declaration" {
			continue
		}
		block, n := fn.ChildByFieldName("body"), fn.ChildByFieldName("name")
		if n == nil || block == nil {
			continue
		}
		m := ts.Methods[strings.ToLower(n.Utf8Text(src))]
		if m == nil {
			continue
		}
		params := map[string]*ParamInfo{}
		for j := range m.Params {
			p := &m.Params[j]
			if strings.Contains(p.Label, "callable") {
				params["$"+p.Name] = p
			}
		}
		if len(params) == 0 {
			continue
		}
		if ret := singleReturn(block); ret != nil && ret.Kind() == "scoped_call_expression" {
			owner, method, args := ret.ChildByFieldName("scope"), ret.ChildByFieldName("name"), ret.ChildByFieldName("arguments")
			if owner != nil && owner.Utf8Text(src) == "self" && method != nil && args != nil {
				target := ts.Methods[strings.ToLower(method.Utf8Text(src))]
				for j := uint(0); target != nil && j < args.NamedChildCount() && int(j) < len(target.Params); j++ {
					if p := params[args.NamedChild(j).Utf8Text(src)]; p != nil {
						wrappers = append(wrappers, link{p, &target.Params[j]})
					}
				}
			}
		}
		type option struct {
			param *ParamInfo
			field string
		}
		options := map[string]option{}
		vars := map[string]string{}
		walkBody(block, func(node *tree_sitter.Node) {
			switch node.Kind() {
			case "assignment_expression":
				lhs, rhs := node.ChildByFieldName("left"), node.ChildByFieldName("right")
				if lhs == nil || lhs.Kind() != "variable_name" || rhs == nil {
					return
				}
				key := lhs.Utf8Text(src)
				typ := factoryType(rhs, src, sc)
				if rhs.Kind() == "conditional_expression" {
					typ = MergeTypes(factoryType(rhs.ChildByFieldName("body"), src, sc), factoryType(rhs.ChildByFieldName("alternative"), src, sc))
				}
				if _, exists := vars[key]; exists {
					typ = ""
					delete(params, key)
					delete(options, key)
				} else if sub := optionalSubscript(rhs); sub != nil {
					field := literal(sub.NamedChild(1), src)
					for j := range m.Params {
						p := &m.Params[j]
						if field != "" && sub.NamedChild(0).Utf8Text(src) == "$"+p.Name {
							options[key] = option{p, field}
							params[key] = &ParamInfo{}
						}
					}
				}
				vars[key] = typ
			case "member_call_expression":
				name, args := node.ChildByFieldName("name"), node.ChildByFieldName("arguments")
				if args == nil || name == nil {
					return
				}
				for j := uint(0); j < args.NamedChildCount(); j++ {
					fn := args.NamedChild(j).NamedChild(0)
					if fn == nil || fn.Kind() != "anonymous_function" && fn.Kind() != "anonymous_function_creation_expression" {
						continue
					}
					captured := map[string]string{}
					for k := uint(0); k < fn.NamedChildCount(); k++ {
						use := fn.NamedChild(k)
						if use.Kind() != "anonymous_function_use_clause" {
							continue
						}
						for l := uint(0); l < use.NamedChildCount(); l++ {
							v := use.NamedChild(l).Utf8Text(src)
							captured[v] = vars[v]
						}
					}
					if method := name.Utf8Text(src); j == 1 && (method == "chunkById" || method == "chunk" || method == "chunkByIdDesc") {
						if ps := fn.ChildByFieldName("parameters"); ps != nil && ps.NamedChildCount() > 0 {
							if batch := ps.NamedChild(0).ChildByFieldName("name"); batch != nil {
								captured[batch.Utf8Text(src)] = collection
							}
						}
					}
					walkBody(fn.ChildByFieldName("body"), func(call *tree_sitter.Node) {
						if call.Kind() != "function_call_expression" {
							return
						}
						callee, values := call.ChildByFieldName("function"), call.ChildByFieldName("arguments")
						if callee == nil || values == nil {
							return
						}
						key := callee.Utf8Text(src)
						p := params[key]
						if _, ok := captured[key]; !ok || p == nil {
							return
						}
						types := make([]string, values.NamedChildCount())
						for k := range types {
							types[k] = captured[values.NamedChild(uint(k)).Utf8Text(src)]
							if p.Callback != nil {
								if k >= len(p.Callback) {
									types[k] = ""
								} else {
									types[k] = MergeTypes(types[k], p.Callback[k])
								}
							}
						}
						p.Callback = types
					})
				}
			}
		})
		for k, opt := range options {
			if p := params[k]; p != nil && len(p.Callback) > 0 {
				if opt.param.Options == nil {
					opt.param.Options = map[string][]string{}
				}
				opt.param.Options[opt.field] = p.Callback
			}
		}
	}
	for _, link := range wrappers {
		link.from.Callback = link.to.Callback
	}
}

func optionalSubscript(v *tree_sitter.Node) *tree_sitter.Node {
	if v != nil && v.Kind() == "binary_expression" {
		op, right := v.ChildByFieldName("operator"), v.ChildByFieldName("right")
		if op != nil && op.Kind() == "??" && right != nil && right.Kind() == "null" {
			v = v.ChildByFieldName("left")
		}
	}
	if v != nil && v.Kind() == "subscript_expression" && v.NamedChildCount() == 2 {
		return v
	}
	return nil
}

func (idx *Index) CallbackType(owner string, types []string, slot uint) string {
	if int(slot) >= len(types) || types[slot] == collection && !idx.IsModel(owner) {
		return ""
	}
	return types[slot]
}

// Connect ['key' => Factory::make()] to the receiving method's callback
// parameter. Keep the literal key and argument position separate.
type callbackUse struct {
	Class, Method, Key string
	Slot               int
}

func (f *fileSymbols) collectOptions(arr *tree_sitter.Node, src []byte, sc *FileScope, class, method string, slot int) {
	for i := uint(0); i < arr.NamedChildCount(); i++ {
		pair := arr.NamedChild(i)
		if pair.Kind() != "array_element_initializer" || pair.NamedChildCount() != 2 {
			continue
		}
		value := pair.NamedChild(1)
		if value.Kind() != "scoped_call_expression" {
			continue
		}
		owner, name := value.ChildByFieldName("scope"), value.ChildByFieldName("name")
		key := literal(pair.NamedChild(0), src)
		if owner == nil || owner.Kind() != "name" && owner.Kind() != "qualified_name" || name == nil || key == "" {
			continue
		}
		factory := strings.ToLower(sc.ResolveClass(owner.Utf8Text(src)) + "::" + name.Utf8Text(src))
		if f.Options == nil {
			f.Options = map[string][]callbackUse{}
		}
		f.Options[factory] = append(f.Options[factory], callbackUse{class, method, key, slot})
	}
}

func (idx *Index) ReturnedCallback(class, method string, slot uint) string {
	factory := strings.ToLower(class + "::" + method)
	var uses []callbackUse
	idx.mu.RLock()
	files := idx.byName[nameKey(method)]
	if len(files) <= 128 {
		for file := range files {
			uses = append(uses, idx.files[file].Options[factory]...)
		}
	}
	idx.mu.RUnlock()
	var typ string
	for _, use := range uses {
		m := idx.FindMethod(use.Class, use.Method)
		if m == nil || use.Slot >= len(m.Params) {
			return ""
		}
		t := idx.CallbackType(use.Class, m.Params[use.Slot].Options[use.Key], slot)
		if t == "" || typ != "" && typ != t {
			return ""
		}
		typ = t
	}
	return typ
}
