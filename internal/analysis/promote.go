package analysis

import (
	"bytes"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

type promotion struct {
	name  string
	edits []lsp.TextEdit
}

func removeStatement(v document.View, n *tree_sitter.Node) lsp.TextEdit {
	start, end := n.StartByte(), n.EndByte()
	line := uint(bytes.LastIndexByte(v.Src[:start], '\n') + 1)
	if next := bytes.IndexByte(v.Src[end:], '\n'); next >= 0 && len(bytes.TrimSpace(v.Src[line:start])) == 0 && len(bytes.TrimSpace(v.Src[end:end+uint(next)])) == 0 {
		start = line
		end += uint(next) + 1
	}
	return editBytes(v, start, end, "")
}

// Promotion moves assignments to the very beginning of the constructor.
// Do not move writes across a call, branch, transformation or parent setup.
func promotions(v document.View, class *tree_sitter.Node, t *index.TypeSymbol, sc *index.FileScope, at uint, version config.PHPVersion) []promotion {
	var constructor *tree_sitter.Node
	props := map[string]*tree_sitter.Node{}
	body := class.ChildByFieldName("body")
	for i := uint(0); i < body.NamedChildCount(); i++ {
		n := body.NamedChild(i)
		switch n.Kind() {
		case "method_declaration":
			if strings.EqualFold(n.ChildByFieldName("name").Utf8Text(v.Src), "__construct") {
				constructor = n
			}
		case "property_declaration":
			if n.ChildByFieldName("attributes") != nil || index.PrecedingPHPDoc(n, v.Src) != "" {
				continue
			}
			var elem *tree_sitter.Node
			for j := uint(0); j < n.NamedChildCount(); j++ {
				child := n.NamedChild(j)
				switch child.Kind() {
				case "visibility_modifier", "readonly_modifier":
					continue
				case "property_element":
					if elem == nil && child.NamedChildCount() == 1 {
						elem = child
						continue
					}
				default:
					if fieldEqual(n, "type", child) {
						continue
					}
				}
				elem = nil
				break
			}
			if elem != nil && elem.ChildByFieldName("name") != nil {
				props[elem.ChildByFieldName("name").Utf8Text(v.Src)] = n
			}
		}
	}
	if constructor == nil || constructor.ChildByFieldName("body") == nil {
		return nil
	}
	params := constructor.ChildByFieldName("parameters")
	args := map[string]*tree_sitter.Node{}
	var selected string
	for i := uint(0); i < params.NamedChildCount(); i++ {
		p := params.NamedChild(i)
		if p.Kind() != "simple_parameter" || p.ChildByFieldName("reference_modifier") != nil || p.ChildByFieldName("attributes") != nil {
			continue
		}
		key := p.ChildByFieldName("name").Utf8Text(v.Src)
		args[key] = p
		if at >= p.StartByte() && at <= p.EndByte() {
			selected = key
		}
	}
	var out []promotion
	block := constructor.ChildByFieldName("body")
	for i := uint(0); i < block.NamedChildCount(); i++ {
		stmt := block.NamedChild(i)
		if stmt.Kind() == "comment" {
			continue
		}
		if stmt.Kind() != "expression_statement" || stmt.NamedChildCount() != 1 || stmt.NamedChild(0).Kind() != "assignment_expression" {
			break
		}
		assign := stmt.NamedChild(0)
		left, right := assign.ChildByFieldName("left"), assign.ChildByFieldName("right")
		if left == nil || right == nil || right.Kind() != "variable_name" || assign.NamedChildCount() != 2 {
			break
		}
		key := right.Utf8Text(v.Src)
		if left.Utf8Text(v.Src) != "$this->"+key[1:] {
			break
		}
		prop, param := props[key], args[key]
		info := t.Properties[key[1:]]
		if prop == nil || param == nil || info == nil || info.Virtual || info.IsStatic || info.IsPromoted || info.NativeType != sc.ParameterType(param, v.Src) {
			break
		}
		if info.IsReadonly && version.LessThan(config.PHP81) {
			break
		}
		if selected != "" && selected != key || at < constructor.StartByte() || at > constructor.EndByte() {
			if at < prop.StartByte() || at > prop.EndByte() {
				continue
			}
		}
		if at >= block.StartByte() && at <= block.EndByte() && (at < stmt.StartByte() || at > stmt.EndByte()) {
			continue
		}
		modifier := info.Visibility + " "
		if info.IsReadonly {
			modifier += "readonly "
		}
		edits := []lsp.TextEdit{removeStatement(v, prop), editBytes(v, param.StartByte(), param.StartByte(), modifier), removeStatement(v, stmt)}
		out = append(out, promotion{key, edits})
		delete(props, key)
	}
	return out
}
