package analysis

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

// Never copy unqualified constants or expressions whose meaning depends
// on the original namespace, imports or access to private members.
var portableDefault = regexp.MustCompile(`(?i)^(?:null|true|false|[-+]?[0-9]+(?:\.[0-9]+)?|\[\s*\]|array\(\s*\)|'(?:[^'\\]|\\.)*'|"(?:[^"$\\]|\\.)*")$`)

func contractType(raw string, owner *index.TypeSymbol) (string, bool) {
	if raw == "" {
		return "", true
	}
	parts := strings.Split(raw, "|")
	for i, p := range parts {
		group := strings.Split(p, "&")
		for j, name := range group {
			switch name {
			case "self":
				group[j] = "\\" + owner.FQN
			case "parent":
				if owner.Parent == "" {
					return "", false
				}
				group[j] = "\\" + owner.Parent
			}
		}
		parts[i] = strings.Join(group, "&")
		if len(group) > 1 && len(parts) > 1 {
			parts[i] = "(" + parts[i] + ")"
		}
	}
	if len(parts) == 2 && parts[1] == "null" && !strings.Contains(parts[0], "&") && parts[0] != "false" && parts[0] != "true" {
		return "?" + parts[0], true
	}
	return strings.Join(parts, "|"), true
}

func contractSignature(method declaredMethod) (string, bool) {
	m := method.Symbol
	if m.IsBuiltin || m.Virtual {
		return "", false
	}
	var params []string
	for _, p := range m.Params {
		typ, ok := contractType(p.NativeType, method.owner)
		if !ok || strings.Contains(p.Label, "#[") || strings.Contains(p.Label, "/*") {
			return "", false
		}
		if typ != "" {
			typ += " "
		}
		if p.ByReference {
			typ += "&"
		}
		if p.Variadic {
			typ += "..."
		}
		label := typ + "$" + p.Name
		if p.Optional {
			_, tail, found := strings.Cut(p.Label, "$"+p.Name)
			if !found {
				return "", false
			}
			raw, found := strings.CutPrefix(strings.TrimSpace(tail), "=")
			raw = strings.TrimSpace(raw)
			if !found || !portableDefault.MatchString(raw) {
				return "", false
			}
			label += " = " + raw
		}
		params = append(params, label)
	}
	prefix := m.Visibility + " "
	if m.IsStatic {
		prefix += "static "
	}
	prefix += "function "
	if m.ReturnsReference {
		prefix += "&"
	}
	signature := prefix + m.Name + "(" + strings.Join(params, ", ") + ")"
	ret, ok := contractType(m.NativeType, method.owner)
	if !ok {
		return "", false
	}
	if ret != "" {
		signature += ": " + ret
	}
	return signature, true
}

func implementMethods(v document.View, idx *index.Index, class *tree_sitter.Node, t *index.TypeSymbol) []lsp.TextEdit {
	if len(t.Interfaces) == 0 && t.Parent == "" && len(t.Traits) == 0 {
		return nil
	}
	h := newHierarchy(idx, t)
	if h.unknownImplementation {
		return nil
	}
	var keys []string
	for key := range h.contracts {
		if m := h.methods[key]; m.Symbol != nil && !m.IsAbstract || h.uncertain[key] || t.Methods[key] != nil && !t.Methods[key].Virtual {
			continue
		}
		keys = append(keys, key)
	}
	slices.Sort(keys)
	if len(keys) == 0 {
		return nil
	}
	unit := indentUnit(v, class)
	indent := indentAt(v, class.StartByte()) + unit
	nl := lineEnding(v)
	var stubs []string
	for _, key := range keys {
		var signature string
		contracts := h.contracts[key]
		for _, candidate := range contracts {
			if !candidate.IsAbstract || candidate.IsFinal {
				continue
			}
			compatible := true
			for _, base := range contracts {
				if base.IsFinal || overrideReason(idx, candidate.declaredMethod, base.declaredMethod, base.traitRequirement) != "" {
					compatible = false
					break
				}
			}
			if !compatible {
				continue
			}
			if text, ok := contractSignature(candidate.declaredMethod); ok {
				signature = text
				break
			}
		}
		if signature == "" {
			return nil
		}
		stubs = append(stubs, indent+signature+nl+indent+"{"+nl+indent+unit+`throw new \LogicException(__METHOD__ . ' not implemented');`+nl+indent+"}")
	}
	body := class.ChildByFieldName("body")
	at := body.EndByte() - 1
	before := strings.TrimRight(string(v.Src[body.StartByte()+1:at]), " \t\r\n")
	start := body.StartByte() + 1 + uint(len(before))
	text := nl + strings.Join(stubs, nl+nl) + nl + indentAt(v, class.StartByte())
	if before != "" {
		text = nl + text
	}
	return []lsp.TextEdit{editBytes(v, start, at, text)}
}

func documentEdit(uri string, version any, edits []lsp.TextEdit) any {
	return map[string]any{"textDocument": map[string]any{"uri": uri, "version": version}, "edits": edits}
}

func extractInterface(v document.View, idx *index.Index, sc *index.FileScope, class *tree_sitter.Node, t *index.TypeSymbol, start, end uint) *lsp.CodeAction {
	path, ok := config.URIToPath(v.URI)
	if !ok {
		return nil
	}
	name := t.Name + "Interface"
	target := filepath.Join(filepath.Dir(path), name+".php")
	if _, err := os.Lstat(target); !os.IsNotExist(err) || sc.ClassImports[strings.ToLower(name)] != "" || idx.FindType(sc.ResolveClass(name)) != nil {
		return nil
	}
	body := class.ChildByFieldName("body")
	var signatures []string
	for i := uint(0); i < body.NamedChildCount(); i++ {
		n := body.NamedChild(i)
		if n.Kind() != "method_declaration" || start >= body.StartByte() && (n.EndByte() <= start || n.StartByte() >= end) {
			continue
		}
		m := t.Methods[strings.ToLower(n.ChildByFieldName("name").Utf8Text(v.Src))]
		if m == nil || m.Visibility != "public" || strings.HasPrefix(m.Name, "__") {
			continue
		}
		sig, ok := contractSignature(declaredMethod{m, t})
		if !ok {
			return nil
		}
		signatures = append(signatures, indentUnit(v, class)+sig+";")
	}
	if len(signatures) == 0 {
		return nil
	}
	nl := lineEnding(v)
	text := "<?php" + nl + nl
	if sc.Namespace != "" {
		text += "namespace " + sc.Namespace + ";" + nl + nl
	}
	text += "interface " + name + nl + "{" + nl + strings.Join(signatures, nl+nl) + nl + "}" + nl
	at := class.ChildByFieldName("name").EndByte()
	suffix := " implements " + name
	for i := uint(0); i < class.NamedChildCount(); i++ {
		c := class.NamedChild(i)
		switch c.Kind() {
		case "base_clause":
			at = c.EndByte()
		case "class_interface_clause":
			at = c.EndByte()
			suffix = ", " + name
		}
	}
	uri := config.PathToURI(target)
	return &lsp.CodeAction{Kind: "refactor.extract.interface", Title: "Extract interface to " + name + ".php", Edit: &lsp.WorkspaceEdit{DocumentChanges: []any{
		map[string]any{"kind": "create", "uri": uri},
		documentEdit(uri, nil, []lsp.TextEdit{{NewText: text}}),
		documentEdit(v.URI, v.Version, []lsp.TextEdit{editBytes(v, at, at, suffix)}),
	}}}
}
