package analysis

import (
	"bytes"
	"strings"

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
	if depth > 48 || r.remaining <= 0 {
		return ""
	}
	r.remaining--
	resolve := func(typ string) string {
		if !strings.Contains(typ, "$") {
			return r.bind(typ, w.sym.Container, w.sym.Container)
		}
		parts := index.SplitType(typ, '|')
		for i, t := range parts {
			if !strings.HasPrefix(t, "$") {
				continue
			}
			param, key, offset := strings.Cut(t, "[")
			parts[i] = ""
			for j, p := range w.sym.Params {
				if "$"+p.Name != param {
					continue
				}
				arg := argumentValue(w.call, uint(j), param, r.src)
				value := r.genericArgument(arg, depth+1)
				if offset {
					for _, f := range index.CommonFields(value) {
						if f.Key == strings.TrimSuffix(key, "]") {
							parts[i] = f.Type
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
	out := w.out
	typ := resolve(out.Type)
	if out.Prior || out.Type == "" && (len(out.Fields) > 0 || out.Append != "") {
		prior := r.expression(w.arg, depth+1)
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
