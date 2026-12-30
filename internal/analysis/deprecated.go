package analysis

import (
	"fmt"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func deprecation(v document.View, n *tree_sitter.Node, msg string) lsp.Diagnostic {
	return lsp.Diagnostic{Code: "php-deprecated", Source: "phplsp", Tags: []int{2}, Severity: lsp.SeverityWarning, Range: v.Lines.RangeFromNode(n, v.Encoding), Message: msg}
}

func (f *flowCheck) deprecated(n *tree_sitter.Node, msg string) {
	if len(f.out) < 200 {
		f.out = append(f.out, deprecation(f.v, n, msg))
	}
}

func (f *flowCheck) deprecatedSymbol(n *tree_sitter.Node, sym *index.Symbol) {
	if sym == nil || sym.Virtual || len(sym.Definitions) > 0 {
		return
	}
	if strings.Contains(sym.Doc, "@deprecated") {
		for _, line := range strings.Split(sym.Doc, "\n") {
			if text, ok := strings.CutPrefix(strings.TrimSpace(line), "@deprecated"); ok && (text == "" || text[0] == ' ' || text[0] == '\t') {
				f.deprecated(n, strings.TrimSpace(sym.FQN+" is deprecated. "+strings.TrimSpace(text)))
				return
			}
		}
	}
	if sym.HasDeprecated && !f.targetVersion.LessThan(config.PHP84) {
		f.deprecated(n, sym.FQN+" is marked #[Deprecated]")
	}
}

type deprecatedAPI struct {
	since  config.PHPVersion
	advice string
}

var deprecatedFunctions = map[string]deprecatedAPI{
	"libxml_disable_entity_loader": {config.PHP80, ""},
	"zip_open":                     {config.PHP80, "Use ZipArchive."},
	"zip_read":                     {config.PHP80, "Use ZipArchive."},
	"zip_close":                    {config.PHP80, "Use ZipArchive."},
	"strftime":                     {config.PHP81, "Use date() or IntlDateFormatter."},
	"gmstrftime":                   {config.PHP81, "Use gmdate() or IntlDateFormatter."},
	"strptime":                     {config.PHP81, "Use date_parse_from_format() or IntlDateFormatter."},
	"date_sunrise":                 {config.PHP81, "Use date_sun_info()."},
	"date_sunset":                  {config.PHP81, "Use date_sun_info()."},
	"mhash":                        {config.PHP81, "Use hash() or hash_hmac()."},
	"mhash_keygen_s2k":             {config.PHP81, ""},
	"mhash_count":                  {config.PHP81, ""},
	"mhash_get_block_size":         {config.PHP81, ""},
	"mhash_get_hash_name":          {config.PHP81, ""},
	"utf8_encode":                  {config.PHP82, "Use mb_convert_encoding() with explicit encodings."},
	"utf8_decode":                  {config.PHP82, "Use mb_convert_encoding() with explicit encodings."},
	"assert_options":               {config.PHP83, ""},
	"lcg_value":                    {config.PHP84, ""},
	"mysqli_ping":                  {config.PHP84, ""},
	"mysqli_kill":                  {config.PHP84, ""},
	"mysqli_refresh":               {config.PHP84, ""},
	"xml_set_object":               {config.PHP84, ""},
}

func (f *flowCheck) checkCall(n *tree_sitter.Node, sym *index.Symbol) {
	if n.HasError() {
		return
	}
	src := f.v.Src
	if n.Kind() == "object_creation_expression" {
		if cls := inferExprClass(n, src, f.scope, f.class, f.idx); cls != "" {
			name := n.NamedChild(0)
			if name == nil {
				return
			}
			if t := f.idx.FindType(cls); t != nil {
				f.deprecatedSymbol(name, &t.Symbol)
			}
			f.deprecatedSymbol(name, sym)
		}
		return
	}
	fn, args := n.ChildByFieldName("function"), n.ChildByFieldName("arguments")
	if fn == nil || args == nil || fn.Kind() != "name" && fn.Kind() != "qualified_name" {
		return
	}
	if sym != nil && !sym.IsBuiltin {
		f.deprecatedSymbol(fn, sym)
		return
	}
	// PHP first tries local and imported functions, then the global fallback.
	candidates := f.scope.ResolveFunctionCandidates(fn.Utf8Text(src))
	if len(candidates) == 0 {
		return
	}
	name := strings.ToLower(candidates[len(candidates)-1])
	if strings.HasPrefix(name, "preg_") {
		f.regexCall(n, name)
	}
	rule, known := deprecatedFunctions[name]
	if !known {
		switch name {
		case "get_class", "get_parent_class", "mb_check_encoding":
			for i := uint(0); i < args.NamedChildCount(); i++ {
				if args.NamedChild(i).Kind() != "comment" {
					return
				}
			}
			rule = deprecatedAPI{config.PHP83, "Pass the object explicitly."}
			if name == "mb_check_encoding" {
				rule = deprecatedAPI{config.PHP81, "Pass the value explicitly."}
			}
		case "ctype_alnum", "ctype_alpha", "ctype_cntrl", "ctype_digit", "ctype_graph", "ctype_lower", "ctype_print", "ctype_punct", "ctype_space", "ctype_upper", "ctype_xdigit":
			value := argumentValue(n, 0, "$text", src)
			if value == nil {
				return
			}
			switch value.Kind() {
			case "integer", "float", "boolean", "null", "array_creation_expression":
				rule = deprecatedAPI{config.PHP81, "Pass a string. Use chr() for an ASCII code."}
			default:
				return
			}
		case "mb_convert_encoding":
			if f.targetVersion.LessThan(config.PHP82) {
				return
			}
			for i, label := range []string{"$to_encoding", "$from_encoding"} {
				if enc, ok := phpLiteral(argumentValue(n, uint(i+1), label, src), src, 0); ok {
					switch strings.ToLower(enc) {
					case "qprint", "base64", "uuencode", "html-entities":
						rule = deprecatedAPI{config.PHP82, "Use a dedicated conversion function for " + enc + "."}
					}
				}
			}
			if rule.advice == "" {
				return
			}
		case "fputcsv", "fgetcsv", "str_getcsv":
			if f.targetVersion.LessThan(config.PHP84) {
				return
			}
			slot := uint(4)
			if name == "str_getcsv" {
				slot = 3
			}
			if argumentValue(n, slot, "$escape", src) != nil {
				return
			}
			rule = deprecatedAPI{config.PHP84, "Pass the escape parameter explicitly."}
		case "trigger_error", "user_error":
			level := argumentValue(n, 1, "$error_level", src)
			if level == nil || !f.globalConstant(level, "E_USER_ERROR") {
				return
			}
			rule = deprecatedAPI{config.PHP84, "Avoid E_USER_ERROR. Throw an exception or use exit()."}
		default:
			return
		}
	}
	if f.targetVersion.LessThan(rule.since) {
		return
	}
	for i := uint(0); i < args.NamedChildCount(); i++ {
		arg := args.NamedChild(i)
		if arg.Kind() == "variadic_placeholder" {
			return
		}
		if !known && arg.Kind() == "argument" {
			if val := expressionChild(arg); val != nil && val.Kind() == "variadic_unpacking" {
				return
			}
		}
	}
	f.deprecated(fn, strings.TrimSpace(fmt.Sprintf("This use of %s() is deprecated since PHP %s. %s", name, rule.since, rule.advice)))
}

var deprecatedConstants = map[string]config.PHPVersion{
	"FILTER_SANITIZE_STRING": config.PHP81, "FILTER_SANITIZE_STRIPPED": config.PHP81,
	"ASSERT_ACTIVE": config.PHP83, "ASSERT_BAIL": config.PHP83, "ASSERT_CALLBACK": config.PHP83,
	"ASSERT_EXCEPTION": config.PHP83, "ASSERT_WARNING": config.PHP83, "MT_RAND_PHP": config.PHP83,
	"E_STRICT": config.PHP84, "CURLOPT_BINARYTRANSFER": config.PHP84,
}

func (f *flowCheck) globalConstant(n *tree_sitter.Node, name string) bool {
	if n.Kind() != "name" && n.Kind() != "qualified_name" {
		return false
	}
	options := f.scope.ResolveConstCandidates(n.Utf8Text(f.v.Src))
	return len(options) > 0 && options[len(options)-1] == name && f.idx.FindConst(options) == nil
}

func (f *flowCheck) checkConstant(n *tree_sitter.Node) {
	src := f.v.Src
	if n.Kind() == "class_constant_access_expression" {
		if n.NamedChildCount() == 2 && n.NamedChild(1).Kind() == "name" && !strings.EqualFold(n.NamedChild(1).Utf8Text(src), "class") {
			scope, name := n.NamedChild(0), n.NamedChild(1)
			if scope.Kind() == "name" || scope.Kind() == "qualified_name" || scope.Kind() == "relative_scope" {
				cls := resolveScopeClass(scope, src, f.scope, f.class, f.idx)
				f.deprecatedSymbol(name, f.idx.FindClassConst(cls, name.Utf8Text(src)))
			}
		}
		return
	}
	p := n.Parent()
	if p == nil {
		return
	}
	switch p.Kind() {
	case "argument":
		if fieldEqual(p, "name", n) {
			return
		}
	case "expression_statement", "binary_expression", "unary_op_expression", "return_statement", "echo_statement", "array_element_initializer", "assignment_expression", "parenthesized_expression", "conditional_expression", "subscript_expression":
	default:
		return
	}
	raw := strings.TrimPrefix(n.Utf8Text(src), "\\")
	if imported := f.scope.ConstImports[raw]; imported != "" {
		raw = imported
	}
	if since, ok := deprecatedConstants[raw]; ok && !f.targetVersion.LessThan(since) && f.globalConstant(n, raw) {
		f.deprecated(n, fmt.Sprintf("%s is deprecated since PHP %s", raw, since))
	}
}

func (f *flowCheck) dynamicWrite(obj, name *tree_sitter.Node, s *locals) {
	src := f.v.Src
	class := ""
	if obj.Utf8Text(src) == "$this" {
		class = f.class
	} else if v := s.vars[obj.Utf8Text(src)]; v != nil && !s.dynamic && strings.HasPrefix(v.typ, "\\") && !strings.ContainsAny(v.typ, "|&") {
		// A factory can declare a base return type and narrow it with @return static.
		r := typeResolver{src: src, scope: f.scope, class: f.class, idx: f.idx, remaining: 256, locals: s}
		class = r.expression(obj, 0)
	}
	key := name.Utf8Text(src)
	if class == "" || strings.ContainsAny(class, "|<:") || f.idx.FindProperty(class, key) != nil || f.guarded(obj, obj.Utf8Text(src), key, false) {
		return
	}
	// A constructor assignment is evidence of a dynamic property, not a
	// declaration. Only diagnose its introduction in the constructor itself.
	if t := f.idx.FindType(class); t != nil && t.DynamicProperties[key] {
		fn := findEnclosingCallable(obj)
		if fn == nil || fn.Kind() != "method_declaration" || fn.ChildByFieldName("name") == nil || !strings.EqualFold(fn.ChildByFieldName("name").Utf8Text(src), "__construct") || class != f.class {
			return
		}
	}
	if !f.closedType(class, "", false, false, map[string]bool{}) {
		return
	}
	f.deprecated(name, fmt.Sprintf("Creating dynamic property %s::$%s is deprecated since PHP 8.2. Declare the property explicitly.", class, key))
}
