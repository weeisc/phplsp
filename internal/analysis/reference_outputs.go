package analysis

import (
	"bytes"
	"strconv"
	"strings"
	"sync"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/index"
)

type callWrite struct {
	sym       *index.Symbol
	out       *index.ReferenceOutput
	call, arg *tree_sitter.Node
}

// Only consider calls that definitely execute in this statement. In
// particular, don't descend into closures or short-circuit expressions.
func (r *typeResolver) callWrites(expr *tree_sitter.Node, name string, depth int) []callWrite {
	if expr != nil && expr.Kind() == "assignment_expression" {
		expr = expr.ChildByFieldName("right")
	}
	if expr == nil || depth > 48 || r.remaining <= 0 {
		return nil
	}
	switch expr.Kind() {
	case "function_call_expression", "member_call_expression", "scoped_call_expression":
	default:
		return nil
	}
	args := expr.ChildByFieldName("arguments")
	if args == nil || !bytes.Contains(r.src[args.StartByte():args.EndByte()], []byte(name)) {
		return nil
	}
	var sym *index.Symbol
	if expr.Kind() == "function_call_expression" {
		sym = resolveCallSymbol(expr, r.src, r.scope, r.class, r.idx)
	} else {
		method := expr.ChildByFieldName("name")
		if method == nil || method.Kind() != "name" || !r.idx.MayWriteOutput(method.Utf8Text(r.src)) {
			return nil
		}
		if expr.Kind() == "scoped_call_expression" {
			sym = resolveCallSymbol(expr, r.src, r.scope, r.class, r.idx)
		} else {
			class := r.expression(expr.ChildByFieldName("object"), depth+1)
			if class != "" && !index.CompositeType(class) {
				sym = r.idx.FindMethod(class, method.Utf8Text(r.src))
			}
		}
	}
	if sym == nil {
		return nil
	}
	var writes []callWrite
	for i, p := range sym.Params {
		if p.Output == nil {
			continue
		}
		arg := argumentValue(expr, uint(i), "$"+p.Name, r.src)
		if arg != nil {
			writes = append(writes, callWrite{sym, p.Output, expr, arg})
		}
	}
	return writes
}

func (r *typeResolver) outputType(w callWrite, depth int) string {
	input := func(slot int) string {
		arg := argumentValue(w.call, uint(slot), "$"+w.sym.Params[slot].Name, r.src)
		return r.genericArgument(arg, depth+1)
	}
	return r.applyOutput(w.sym, w.out, input, func() string { return r.expression(w.arg, depth+1) }, depth, nil)
}

// Resolve against the live index so editing the leaf invalidates every
// wrapper, even when the calling file was restored from the workspace cache.
func (r *typeResolver) applyOutput(sym *index.Symbol, out *index.ReferenceOutput, input func(int) string, previous func() string, depth int, chain []*index.ReferenceOutput) string {
	if depth > 48 || r.remaining <= 0 || len(chain) >= 12 {
		return ""
	}
	for _, active := range chain {
		if active == out {
			return ""
		}
	}
	chain = append(chain, out)
	r.remaining--
	var resolve func(string) string
	resolve = func(typ string) string {
		if !strings.ContainsAny(typ, "$@") {
			return r.bind(typ, sym.Container, sym.Container)
		}
		parts := index.SplitType(typ, '|')
		for i, t := range parts {
			if strings.HasPrefix(t, "@") {
				id, err := strconv.Atoi(t[1:])
				if err != nil || id < 0 || id >= len(out.Forwards) || r.remaining <= 0 {
					return ""
				}
				r.remaining--
				fw := out.Forwards[id]
				before := sync.OnceValue(func() string {
					if fw.Previous == "@prior" {
						return previous()
					}
					return resolve(fw.Previous)
				})
				var callee *index.Symbol
				if fw.Method == "" {
					callee = r.idx.FindFunction(fw.Functions)
				} else {
					class := fw.Class
					if class == "self" {
						class = sym.Container
					}
					callee = r.idx.FindMethod(class, fw.Method)
				}
				p, args := forwardedOutput(callee, fw)
				// A direct recursive pass through the same reference slot
				// with no other output cannot replace the incoming object.
				unchanged := p == out && out.Type == t && fw.Previous == "@prior" && len(out.Fields) == 0 && out.Append == ""
				if p == nil || unchanged {
					parts[i] = before()
				} else {
					parts[i] = r.applyOutput(callee, p, func(slot int) string { return resolve(args[slot]) }, before, depth+1, chain)
				}
				continue
			}
			if !strings.HasPrefix(t, "$") {
				continue
			}
			param, key, offset := strings.Cut(t, "[")
			parts[i] = ""
			for j, p := range sym.Params {
				if "$"+p.Name != param {
					continue
				}
				value := input(j)
				if offset {
					for _, field := range index.CommonFields(value) {
						if field.Key == strings.TrimSuffix(key, "]") {
							parts[i] = field.Type
							break
						}
					}
				} else {
					parts[i] = value
				}
				break
			}
		}
		return index.MergeTypes(parts...)
	}
	typ := resolve(out.Type)
	if out.Prior || out.Type == "" && (len(out.Fields) > 0 || out.Append != "") {
		prior := previous()
		if out.Prior {
			typ = index.MergeTypes(prior, typ)
		} else {
			typ = prior
		}
	}
	if out.Append != "" {
		item := resolve(out.Append)
		if old := index.CollectionElement(typ); old != "" {
			item = index.MergeTypes(old, item)
		}
		if item != "" {
			typ = "array<" + item + ">"
		}
	}
	if len(out.Fields) > 0 {
		var fields []fieldWrite
		for _, f := range out.Fields {
			fields = append(fields, fieldWrite{key: f.Key, typ: resolve(f.Type), optional: f.Optional})
		}
		typ = r.updateFields(typ, fields, depth+1)
	}
	return typ
}

// A simple argument may be preceded by an opening parenthesis, a comma,
// or the colon of a named argument. Regular variable reads are much cheaper.
func possibleArgument(src []byte, name string) bool {
	for name != "" && len(src) > 0 {
		i := bytes.Index(src, []byte(name))
		if i < 0 {
			return false
		}
		if prev := bytes.TrimRight(src[:i], " \r\n\t"); len(prev) > 0 && bytes.IndexByte([]byte("(,:"), prev[len(prev)-1]) >= 0 {
			return true
		}
		src = src[i+len(name):]
	}
	return false
}

// Arguments can change order at every hop. Only an actual by-reference
// parameter can change the caller's value.
func forwardedOutput(sym *index.Symbol, fw index.OutputForward) (*index.ReferenceOutput, []string) {
	if sym == nil {
		return nil, nil
	}
	args := make([]string, len(sym.Params))
	var out *index.ReferenceOutput
	for i, a := range fw.Arguments {
		slot := i
		if a.Name != "" {
			slot = -1
			for j, p := range sym.Params {
				if p.Name == a.Name {
					slot = j
					break
				}
			}
		}
		if slot < 0 || slot >= len(args) {
			return nil, nil
		}
		if i == fw.Slot {
			out = sym.Params[slot].Output
		}
		args[slot] = a.Type
	}
	return out, args
}
