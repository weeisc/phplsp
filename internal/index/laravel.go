package index

import (
	"regexp"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/lsp"
)

const (
	providerClass  = "Illuminate\\Support\\ServiceProvider"
	modelClass     = "Illuminate\\Database\\Eloquent\\Model"
	facadeClass    = "Illuminate\\Support\\Facades\\Facade"
	ContainerClass = "Illuminate\\Contracts\\Container\\Container"
	builder        = "Illuminate\\Database\\Eloquent\\Builder"
	collection     = "Illuminate\\Database\\Eloquent\\Collection"
)

func (idx *Index) IsProvider(name string) bool { return idx.derivesFrom(name, providerClass) }

func (idx *Index) IsModel(name string) bool {
	return idx.derivesFrom(name, modelClass) || idx.derivesFrom(name, "Illuminate\\Foundation\\Auth\\User")
}

// Match only static keys. Never execute application code to resolve a binding.
func literal(n *tree_sitter.Node, src []byte) string {
	if n == nil || n.Kind() != "string" && n.Kind() != "encapsed_string" {
		return ""
	}
	s := n.Utf8Text(src)
	if len(s) < 2 || strings.Contains(s, "$") {
		return ""
	}
	return strings.ReplaceAll(s[1:len(s)-1], "\\\\", "\\")
}

func ClassLiteral(n *tree_sitter.Node, src []byte, sc *FileScope) string {
	if n == nil || n.Kind() != "class_constant_access_expression" || n.NamedChildCount() != 2 || !strings.EqualFold(n.NamedChild(1).Utf8Text(src), "class") {
		return ""
	}
	c := n.NamedChild(0)
	if c.Kind() != "name" && c.Kind() != "qualified_name" {
		return ""
	}
	return sc.ResolveClass(c.Utf8Text(src))
}

func ArgumentKey(call *tree_sitter.Node, i uint, src []byte, sc *FileScope) string {
	args := call.ChildByFieldName("arguments")
	if args == nil || args.NamedChildCount() <= i {
		return ""
	}
	arg := args.NamedChild(i)
	if arg.Kind() != "argument" || arg.NamedChildCount() == 0 {
		return ""
	}
	value := arg.NamedChild(arg.NamedChildCount() - 1)
	if key := ClassLiteral(value, src, sc); key != "" {
		return key
	}
	return literal(value, src)
}

var className = regexp.MustCompile(`^[a-zA-Z_\x{80}-\x{10ffff}][a-zA-Z_0-9\\\x{80}-\x{10ffff}]*$`)

// Only use indexed provider ancestry while the index read lock is held.
// Loading a missing parent here would require the write lock.
func (idx *Index) providerLocked(ts *TypeSymbol) bool {
	for depth := 0; ts != nil && depth < 64; depth++ {
		if strings.EqualFold(ts.Parent, providerClass) || strings.EqualFold(ts.Parent, "Illuminate\\Foundation\\Support\\Providers\\AuthServiceProvider") {
			return true
		}
		ts = idx.typesByFQN[strings.ToLower(ts.Parent)]
	}
	return false
}

func (idx *Index) BoundType(key string) string {
	if key == "" {
		return ""
	}
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	var target string
	if idx.bootstrap != nil {
		target = idx.bootstrap.Bootstrap[key]
	}
	for owner, value := range idx.bindings[key] {
		if !idx.providerLocked(owner) {
			continue
		}
		if target != "" && target != value {
			target = ""
			break
		}
		target = value
	}
	if target != "" {
		return target
	}
	if key == "request" {
		return "Illuminate\\Http\\Request"
	}
	if className.MatchString(key) {
		return key
	}
	return ""
}

func (ts *TypeSymbol) readBindings(body *tree_sitter.Node, src []byte, sc *FileScope, receiver string) {
	for i := uint(0); i < body.NamedChildCount(); i++ {
		statement := body.NamedChild(i)
		if statement.Kind() != "expression_statement" {
			continue
		}
		call := statement.NamedChild(0)
		if call == nil || call.Kind() != "member_call_expression" {
			continue
		}
		obj, name := call.ChildByFieldName("object"), call.ChildByFieldName("name")
		if obj == nil || name == nil || obj.Utf8Text(src) != receiver {
			continue
		}
		switch strings.ToLower(name.Utf8Text(src)) {
		case "bind", "singleton", "scoped":
			key, target := ArgumentKey(call, 0, src, sc), ArgumentKey(call, 1, src, sc)
			if target == "" {
				if args := call.ChildByFieldName("arguments"); args != nil && args.NamedChildCount() == 2 {
					target = factoryType(args.NamedChild(1).NamedChild(0), src, sc)
				}
			}
			ts.addBinding(key, target)
		}
	}
}

var methodDoc = regexp.MustCompile(`^@method\s+(?:(static)\s+)?(\S+)\s+(\w+)\(([^)]*)\)`)
var propertyDoc = regexp.MustCompile(`^@property(?:-read|-write)?\s+(\S+)\s+\$(\w+)`)
var capitals = regexp.MustCompile("[A-Z]")

func (ts *TypeSymbol) extractLaravel(n, body *tree_sitter.Node, src []byte, lines *document.LineIndex, enc document.Encoding, sc *FileScope) {
	virtual := func(name, typ string, at lsp.Range) *Symbol {
		return &Symbol{Name: "$" + name, Kind: lsp.SymbolProperty, Container: ts.FQN, FQN: ts.FQN + "::$" + name, Detail: typ + " $" + name, ObjectType: sc.ObjectType(typ), Virtual: true, URI: ts.URI, SelectionRange: at, Range: at, Visibility: "public"}
	}
	if ts.Doc != "" {
		comment := n.PrevSibling()
		for _, line := range strings.Split(ts.Doc, "\n") {
			p := propertyDoc.FindStringSubmatch(line)
			m := methodDoc.FindStringSubmatch(line)
			if p == nil && m == nil {
				continue
			}
			at := ts.SelectionRange
			if comment != nil {
				if offset := strings.Index(comment.Utf8Text(src), line); offset >= 0 {
					start := comment.StartByte() + uint(offset)
					at = lines.RangeFromBytes(start, start+uint(len(line)), enc)
				}
			}
			if p != nil && ts.Properties[p[2]] == nil {
				sym := virtual(p[2], p[1], at)
				sym.Doc = line
				sym.ObjectType = sc.laravelType(p[1])
				sc.virtualGeneric(ts, sym, p[1])
				ts.Properties[p[2]] = sym
			}
			if m != nil && ts.Methods[strings.ToLower(m[3])] == nil {
				sym := &Symbol{Name: m[3], FQN: ts.FQN + "::" + m[3], Container: ts.FQN, Kind: lsp.SymbolMethod, URI: ts.URI, Range: at, SelectionRange: at, Virtual: true, IsStatic: m[1] != "", Visibility: "public", Detail: strings.TrimPrefix(line, "@method "), ObjectType: sc.laravelType(m[2])}
				sc.virtualGeneric(ts, sym, m[2])
				for _, param := range strings.Split(m[4], ",") {
					if _, tail, ok := strings.Cut(param, "$"); ok {
						sym.Params = append(sym.Params, ParamInfo{Name: strings.TrimSpace(strings.SplitN(tail, "=", 2)[0]), Label: strings.TrimSpace(param)})
					}
				}
				ts.Methods[strings.ToLower(m[3])] = sym
			}
		}
	}
	if ts.Parent == "" {
		return
	}
	field := func(name, typ, obj string, at lsp.Range) {
		if name == "" || ts.Properties[name] != nil {
			return
		}
		if ts.ModelFields == nil {
			ts.ModelFields = map[string]*Symbol{}
		}
		if typ == "mixed" && ts.ModelFields[name] != nil {
			return
		}
		sym := virtual(name, typ, at)
		sym.ObjectType = obj
		ts.ModelFields[name] = sym
	}
	for i := uint(0); i < body.NamedChildCount(); i++ {
		node := body.NamedChild(i)
		var arr *tree_sitter.Node
		var kind string
		switch node.Kind() {
		case "property_declaration":
			for j := uint(0); j < node.NamedChildCount(); j++ {
				pe := node.NamedChild(j)
				if pe.Kind() == "property_element" && pe.NamedChildCount() >= 2 {
					kind = strings.TrimPrefix(pe.NamedChild(0).Utf8Text(src), "$")
					arr = pe.NamedChild(1)
				}
			}
		case "method_declaration":
			ident, b := node.ChildByFieldName("name"), node.ChildByFieldName("body")
			if ident == nil || b == nil {
				continue
			}
			name := ident.Utf8Text(src)
			if name == "register" || name == "boot" {
				ts.readBindings(b, src, sc, "$this->app")
				ts.readMacros(b, src, lines, enc, sc)
			}
			method := ts.Methods[strings.ToLower(name)]
			if strings.HasPrefix(name, "get") && strings.HasSuffix(name, "Attribute") && len(name) > 12 {
				key := snakeCase(name[3 : len(name)-9])
				typ := method.ObjectType
				if t := node.ChildByFieldName("return_type"); t != nil {
					typ = t.Utf8Text(src)
				}
				if typ == "" {
					typ = "mixed"
				}
				field(key, typ, method.ObjectType, method.SelectionRange)
			}
			if name == "getFacadeAccessor" {
				ts.readAccessor(b, body, src, sc)
				continue
			}
			ret := singleReturn(b)
			if ret == nil {
				continue
			}
			if method.ObjectType == "Illuminate\\Database\\Eloquent\\Casts\\Attribute" {
				typ := attributeType(ret, src, sc)
				obj := typ
				if typ == "" {
					typ = "mixed"
				}
				field(snakeCase(name), typ, obj, method.SelectionRange)
				continue
			}
			switch name {
			case "casts":
				kind, arr = "casts", ret
			default:
				for ret != nil && ret.Kind() == "member_call_expression" {
					obj, fn := ret.ChildByFieldName("object"), ret.ChildByFieldName("name")
					if obj == nil || fn == nil {
						break
					}
					if obj.Kind() == "variable_name" && obj.Utf8Text(src) == "$this" {
						target := ArgumentKey(ret, 0, src, sc)
						if !className.MatchString(target) {
							break
						}
						typ := target
						switch fn.Utf8Text(src) {
						case "hasMany", "belongsToMany", "morphMany", "morphToMany", "morphedByMany", "hasManyThrough":
							typ = collection + "<" + target + ">"
						case "hasOne", "belongsTo", "morphOne", "hasOneThrough":
						default:
							typ = ""
						}
						if typ != "" {
							field(name, typ, typ, method.SelectionRange)
							if ts.Relations == nil {
								ts.Relations = map[string]string{}
							}
							ts.Relations[strings.ToLower(name)] = target
						}
						break
					}
					ret = obj
				}
			}
		}
		if arr == nil || arr.Kind() != "array_creation_expression" {
			continue
		}
		if kind == "bindings" || kind == "singletons" {
			for j := uint(0); j < arr.NamedChildCount(); j++ {
				pair := arr.NamedChild(j)
				if pair.Kind() == "array_element_initializer" && pair.NamedChildCount() == 2 {
					ts.addBinding(ClassLiteral(pair.NamedChild(0), src, sc), ClassLiteral(pair.NamedChild(1), src, sc))
				}
			}
			continue
		}
		if kind != "casts" && kind != "fillable" && kind != "appends" && kind != "attributes" {
			continue
		}
		for j := uint(0); j < arr.NamedChildCount(); j++ {
			pair := arr.NamedChild(j)
			if pair.Kind() != "array_element_initializer" || pair.NamedChildCount() == 0 {
				continue
			}
			key := pair.NamedChild(0)
			typ, obj := "mixed", ""
			if kind == "casts" && pair.NamedChildCount() == 2 {
				val := pair.NamedChild(1)
				typ, obj = castType(literal(val, src), ClassLiteral(val, src, sc))
			}
			name := literal(key, src)
			field(name, typ, obj, lines.RangeFromNode(key, enc))
			if sym := ts.ModelFields[name]; kind == "casts" && sym != nil && obj != "" && pair.NamedChildCount() == 2 && pair.NamedChild(1).Kind() == "class_constant_access_expression" {
				sym.ClassCast = true
			}
		}
	}
}

func singleReturn(body *tree_sitter.Node) *tree_sitter.Node {
	var ret *tree_sitter.Node
	for i := uint(0); i < body.NamedChildCount(); i++ {
		stmt := body.NamedChild(i)
		if stmt.Kind() == "comment" {
			continue
		}
		if stmt.Kind() != "return_statement" || ret != nil {
			return nil
		}
		ret = stmt.NamedChild(0)
	}
	return ret
}

func castType(raw, class string) (string, string) {
	if class != "" {
		return class, class
	}
	switch strings.SplitN(raw, ":", 2)[0] {
	case "int", "integer", "timestamp":
		return "int", ""
	case "bool", "boolean":
		return "bool", ""
	case "real", "float", "double":
		return "float", ""
	case "array", "json":
		return "array", ""
	case "string", "decimal", "hashed":
		return "string", ""
	case "object":
		return "object", ""
	case "date", "datetime":
		return "Illuminate\\Support\\Carbon", "Illuminate\\Support\\Carbon"
	case "immutable_date", "immutable_datetime":
		return "Carbon\\CarbonImmutable", "Carbon\\CarbonImmutable"
	case "collection":
		return "Illuminate\\Support\\Collection", "Illuminate\\Support\\Collection"
	}
	return "mixed", ""
}

func (sc *FileScope) laravelType(raw string) string {
	if strings.HasPrefix(raw, "Collection<") && sc.ResolveClass("Collection") == qualify(sc.Namespace, "Collection") {
		raw = "\\" + collection + strings.TrimPrefix(raw, "Collection")
	}
	return sc.DocumentedType(raw)
}

func (ts *TypeSymbol) addBinding(key, target string) {
	if key != "" && className.MatchString(target) {
		if ts.Bindings == nil {
			ts.Bindings = make(map[string]string)
		}
		ts.Bindings[key] = target
	}
}

func factoryType(value *tree_sitter.Node, src []byte, sc *FileScope) string {
	if value == nil {
		return ""
	}
	switch value.Kind() {
	case "arrow_function", "anonymous_function", "anonymous_function_creation_expression":
		body := value.ChildByFieldName("body")
		if body != nil && body.Kind() == "compound_statement" {
			body = factoryReturn(body)
		}
		if body != nil && body.Kind() == "object_creation_expression" {
			return factoryType(body, src, sc)
		}
		if t := value.ChildByFieldName("return_type"); t != nil {
			return sc.ObjectType(t.Utf8Text(src))
		}
	case "object_creation_expression":
		if c := value.NamedChild(0); c != nil && (c.Kind() == "name" || c.Kind() == "qualified_name") {
			return sc.ResolveClass(c.Utf8Text(src))
		}
	}
	return ""
}

func attributeType(ret *tree_sitter.Node, src []byte, sc *FileScope) string {
	args := ret.ChildByFieldName("arguments")
	if args == nil {
		return ""
	}
	for i := uint(0); i < args.NamedChildCount(); i++ {
		arg := args.NamedChild(i)
		if arg.Kind() != "argument" || arg.NamedChildCount() == 0 {
			continue
		}
		if label := arg.ChildByFieldName("name"); label != nil && label.Utf8Text(src) != "get" {
			continue
		}
		if i > 0 && arg.ChildByFieldName("name") == nil {
			continue
		}
		return factoryType(arg.NamedChild(arg.NamedChildCount()-1), src, sc)
	}
	return ""
}

func snakeCase(name string) string {
	return strings.ToLower(strings.TrimPrefix(capitals.ReplaceAllString(name, "_$0"), "_"))
}

func IterableElement(typ string) string {
	return containerElement(typ, true)
}

func IsCollection(typ string) bool {
	base, _, _ := strings.Cut(typ, "<")
	return base == collection || base == SupportCollection
}

func CollectionElement(typ string) string {
	return containerElement(typ, false)
}

func containerElement(typ string, iterable bool) string {
	if strings.HasPrefix(typ, "array{") {
		var values []string
		for _, part := range SplitType(typ, '|') {
			fields := ShapeFields(part)
			if len(fields) == 0 {
				return ""
			}
			for _, f := range fields {
				values = append(values, f.Type)
			}
		}
		return MergeTypes(values...)
	}
	if !strings.Contains(typ, "<") {
		return ""
	}
	parts := SplitType(typ, '|')
	for i, part := range parts {
		base, args := GenericParts(part)
		if len(args) != 1 || !(base == collection || base == SupportCollection || base == "array" || iterable && base == "iterable") {
			return ""
		}
		parts[i] = args[0]
	}
	if len(parts) == 1 {
		return parts[0]
	}
	return MergeTypes(parts...)
}

// A factory may prepare constructor arguments before its final return.
// Do not choose a target when there are branches or multiple returns.
func factoryReturn(body *tree_sitter.Node) *tree_sitter.Node {
	var ret *tree_sitter.Node
	for i := uint(0); i < body.NamedChildCount(); i++ {
		s := body.NamedChild(i)
		if s.Kind() == "comment" {
			continue
		}
		if ret != nil {
			return nil
		}
		switch s.Kind() {
		case "expression_statement":
			if expr := s.NamedChild(0); expr == nil || expr.Kind() != "assignment_expression" {
				return nil
			}
		case "return_statement":
			ret = s.NamedChild(0)
		default:
			return nil
		}
	}
	return ret
}

var registrationGuard = regexp.MustCompile(`^\(\s*!\s*static::\$\w+\s*\)$`)

// Some facades lazily register their own contract inside a one-time guard.
// Keep the mapping local to this facade, not the global container.
func (ts *TypeSymbol) readAccessor(b, body *tree_sitter.Node, src []byte, sc *FileScope) {
	ret := singleReturn(b)
	var guarded TypeSymbol
	if ret == nil && b.NamedChildCount() == 2 {
		guard, last := b.NamedChild(0), b.NamedChild(1)
		if guard.Kind() != "if_statement" || guard.ChildByFieldName("alternative") != nil || last.Kind() != "return_statement" {
			return
		}
		cond, block := guard.ChildByFieldName("condition"), guard.ChildByFieldName("body")
		if cond == nil || block == nil || !registrationGuard.MatchString(cond.Utf8Text(src)) {
			return
		}
		guarded.readBindings(block, src, sc, "static::$app")
		ret = last.NamedChild(0)
	}
	if ret == nil {
		return
	}
	if ret.Kind() == "scoped_call_expression" && (ret.Utf8Text(src) == "static::getContract()" || ret.Utf8Text(src) == "self::getContract()") {
		for i := uint(0); i < body.NamedChildCount(); i++ {
			m := body.NamedChild(i)
			if m.Kind() != "method_declaration" {
				continue
			}
			name, code := m.ChildByFieldName("name"), m.ChildByFieldName("body")
			if name != nil && name.Utf8Text(src) == "getContract" && code != nil {
				ret = singleReturn(code)
				break
			}
		}
	}
	ts.Accessor = ClassLiteral(ret, src, sc)
	if ts.Accessor == "" {
		ts.Accessor = literal(ret, src)
	}
	if target := guarded.Bindings[ts.Accessor]; target != "" {
		ts.Accessor = target
	}
}

// Only index unconditional, literal registrations in a provider's boot/register.
func (ts *TypeSymbol) readMacros(body *tree_sitter.Node, src []byte, lines *document.LineIndex, enc document.Encoding, sc *FileScope) {
	for i := uint(0); i < body.NamedChildCount(); i++ {
		stmt := body.NamedChild(i)
		if stmt.Kind() != "expression_statement" {
			continue
		}
		call := stmt.NamedChild(0)
		if call == nil || call.Kind() != "scoped_call_expression" {
			continue
		}
		scope, name, args := call.ChildByFieldName("scope"), call.ChildByFieldName("name"), call.ChildByFieldName("arguments")
		if scope == nil || scope.Kind() != "name" && scope.Kind() != "qualified_name" || name == nil || name.Utf8Text(src) != "macro" || args == nil || args.NamedChildCount() != 2 {
			continue
		}
		key, fn := args.NamedChild(0).NamedChild(0), args.NamedChild(1).NamedChild(0)
		method := literal(key, src)
		if method == "" || fn == nil || fn.Kind() != "anonymous_function" && fn.Kind() != "anonymous_function_creation_expression" && fn.Kind() != "arrow_function" {
			continue
		}
		class := sc.ResolveClass(scope.Utf8Text(src))
		ts.Macros = append(ts.Macros, &Symbol{
			Name: method, FQN: class + "::" + method, Container: class, Kind: lsp.SymbolMethod,
			Visibility: "public", Virtual: true, IsStatic: true, URI: ts.URI,
			Range: lines.RangeFromNode(call, enc), SelectionRange: lines.RangeFromNode(key, enc),
			Params: sc.extractParams(fn, src), Detail: methodSignature(fn, method, src), ObjectType: sc.DeclaredType(fn, src, "", "@return", ""),
		})
	}
}

// Do not guess which provider wins when two register the same name.
func (idx *Index) macrosFor(class string) map[string]*Symbol {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	var out map[string]*Symbol
	for ts := range idx.macroProviders {
		if !idx.providerLocked(ts) {
			continue
		}
		for _, m := range ts.Macros {
			for current, depth := class, 0; current != "" && depth < 64; depth++ {
				if strings.EqualFold(current, m.Container) {
					if out == nil {
						out = make(map[string]*Symbol)
					}
					key := strings.ToLower(m.Name)
					if _, conflict := out[key]; conflict {
						out[key] = nil
					} else {
						out[key] = m
					}
					break
				}
				parent := idx.typesByFQN[strings.ToLower(current)]
				if parent == nil {
					break
				}
				current = parent.Parent
			}
		}
	}
	return out
}
