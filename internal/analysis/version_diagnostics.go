package analysis

import (
	"fmt"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/lsp"
)

// VersionDiagnostics reports PHP syntax constructs that require a newer PHP version
// than target (e.g. flagging 8.2/8.3/8.4 syntax when target is 8.1).
func VersionDiagnostics(v document.View, target config.PHPVersion) []lsp.Diagnostic {
	diags := make([]lsp.Diagnostic, 0)
	if v.Root == nil {
		return diags
	}
	walkVersionDiagnostics(v.Root, v, target, &diags)
	return diags
}

func walkVersionDiagnostics(n *tree_sitter.Node, v document.View, target config.PHPVersion, out *[]lsp.Diagnostic) {
	if n.IsError() || n.IsMissing() {
		return
	}

	kind := n.Kind()
	switch kind {
	case "formal_parameters":
		if !n.HasError() && !target.LessThan(config.PHP80) {
			checkParameterDeprecations(n, v, target, out)
		}
	case "dynamic_variable_name":
		if p := n.Parent(); p != nil && (p.Kind() == "encapsed_string" || p.Kind() == "heredoc_body" || p.Kind() == "shell_command_expression") && !target.LessThan(config.PHP82) && strings.HasPrefix(n.Utf8Text(v.Src), "${") {
			*out = append(*out, deprecation(v, n, "The ${...} interpolation syntax is deprecated since PHP 8.2. Use {$var} or {${expr}}."))
		}
	case "reference_modifier":
		if p := n.Parent(); p != nil && isCallable(p) && !target.LessThan(config.PHP81) {
			if typ := p.ChildByFieldName("return_type"); typ != nil && strings.EqualFold(typ.Utf8Text(v.Src), "void") {
				*out = append(*out, deprecation(v, n, "Returning void by reference is deprecated since PHP 8.1"))
			}
		}
	case "readonly_modifier":
		if parent := n.Parent(); parent != nil {
			switch parent.Kind() {
			case "class_declaration":
				if target.LessThan(config.PHP82) {
					addVersionDiag(out, v, n, config.PHP82, target, "readonly classes")
				}
			case "anonymous_class":
				if target.LessThan(config.PHP83) {
					addVersionDiag(out, v, n, config.PHP83, target, "anonymous readonly classes")
				}
			}
		}

	case "disjunctive_normal_form_type":
		if target.LessThan(config.PHP82) {
			addVersionDiag(out, v, n, config.PHP82, target, "DNF types")
		}

	case "primitive_type":
		if target.LessThan(config.PHP82) {
			txt := strings.ToLower(n.Utf8Text(v.Src))
			parent := n.Parent()
			inUnion := parent != nil && (parent.Kind() == "union_type" || parent.Kind() == "disjunctive_normal_form_type")
			switch txt {
			case "true":
				addVersionDiag(out, v, n, config.PHP82, target, "the 'true' type")
			case "null", "false":
				if !inUnion {
					addVersionDiag(out, v, n, config.PHP82, target, fmt.Sprintf("standalone '%s' type", txt))
				}
			}
		}

	case "const_declaration":
		if parent := n.Parent(); parent != nil && parent.Kind() == "declaration_list" {
			owner := parent.Parent()
			if owner != nil && owner.Kind() == "trait_declaration" && target.LessThan(config.PHP82) {
				addVersionDiag(out, v, n, config.PHP82, target, "constants in traits")
			}
			if typeNode := n.ChildByFieldName("type"); typeNode != nil && target.LessThan(config.PHP83) {
				addVersionDiag(out, v, typeNode, config.PHP83, target, "typed class constants")
			}
		}

	case "class_constant_access_expression":
		if target.LessThan(config.PHP83) && n.NamedChildCount() >= 2 {
			member := n.NamedChild(1)
			if member != nil && member.Kind() != "name" {
				addVersionDiag(out, v, member, config.PHP83, target, "dynamic class constant fetch")
			}
		}

	case "property_hook_list":
		if target.LessThan(config.PHP84) {
			addVersionDiag(out, v, n, config.PHP84, target, "property hooks")
		}

	case "visibility_modifier":
		if target.LessThan(config.PHP84) && findFirstNamedChild(n, "operation") != nil {
			addVersionDiag(out, v, n, config.PHP84, target, "asymmetric visibility")
		}

	case "member_access_expression", "nullsafe_member_access_expression", "member_call_expression", "nullsafe_member_call_expression":
		if target.LessThan(config.PHP84) {
			if obj := n.ChildByFieldName("object"); obj != nil && obj.Kind() == "object_creation_expression" {
				addVersionDiag(out, v, obj, config.PHP84, target, "accessing members on 'new' without parentheses")
			}
		}
	}

	for i := uint(0); i < n.ChildCount(); i++ {
		if c := n.Child(i); c != nil && c.IsNamed() {
			walkVersionDiagnostics(c, v, target, out)
		}
	}
}

func addVersionDiag(out *[]lsp.Diagnostic, v document.View, n *tree_sitter.Node, required, target config.PHPVersion, feature string) {
	*out = append(*out, lsp.Diagnostic{
		Range:    v.Lines.RangeFromNode(n, v.Encoding),
		Severity: lsp.SeverityError,
		Source:   "phplsp",
		Code:     fmt.Sprintf("php-version-%d%d", required.Major, required.Minor),
		Message:  fmt.Sprintf("%s requires PHP %s+ (target is PHP %s)", feature, required, target),
	})
}

func checkParameterDeprecations(params *tree_sitter.Node, v document.View, target config.PHPVersion, out *[]lsp.Diagnostic) {
	required := false
	for i := params.NamedChildCount(); i > 0; i-- {
		p := params.NamedChild(i - 1)
		name := p.ChildByFieldName("name")
		if name == nil || p.Kind() == "variadic_parameter" {
			continue
		}
		value := p.ChildByFieldName("default_value")
		if value == nil {
			required = true
			continue
		}
		since := config.PHP80
		if typ := p.ChildByFieldName("type"); typ != nil && value.Kind() == "null" {
			// PHP started reporting ?T = null in 8.1 and T|null = null in 8.3.
			// Implicit nullability has its own warning instead.
			switch {
			case typ.Kind() == "optional_type":
				since = config.PHP81
			case explicitNullable(typ, v.Src):
				since = config.PHP83
			default:
				if !target.LessThan(config.PHP84) {
					*out = append(*out, deprecation(v, name, "Implicitly nullable parameters are deprecated since PHP 8.4. Declare null explicitly."))
				}
				continue
			}
		}
		if required && !target.LessThan(since) {
			*out = append(*out, deprecation(v, name, fmt.Sprintf("An optional parameter before a required parameter is deprecated since PHP %s", since)))
		}
	}
}

func explicitNullable(n *tree_sitter.Node, src []byte) bool {
	if n.Kind() == "optional_type" {
		return true
	}
	if n.Kind() == "primitive_type" {
		typ := n.Utf8Text(src)
		return strings.EqualFold(typ, "null") || strings.EqualFold(typ, "mixed")
	}
	for i := uint(0); i < n.NamedChildCount(); i++ {
		if explicitNullable(n.NamedChild(i), src) {
			return true
		}
	}
	return false
}
