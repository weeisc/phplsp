package index

import (
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"
)

// A registry may expose a class-string column of a constant table through
// get($id,$key) -> self::lookup(self::TABLE,$id,$key). Only keep columns
// containing explicit class literals in every row.
func classColumns(table *tree_sitter.Node, src []byte, sc *FileScope) map[string]string {
	if table == nil || table.Kind() != "array_creation_expression" {
		return nil
	}
	columns := map[string]string{}
	rows := 0
	for i := uint(0); i < table.NamedChildCount(); i++ {
		entry := table.NamedChild(i)
		if entry.Kind() == "comment" {
			continue
		}
		if entry.Kind() != "array_element_initializer" || entry.NamedChildCount() == 0 {
			return nil
		}
		row := entry.NamedChild(entry.NamedChildCount() - 1)
		if row.Kind() != "array_creation_expression" {
			return nil
		}
		values := map[string]string{}
		for j := uint(0); j < row.NamedChildCount(); j++ {
			field := row.NamedChild(j)
			if field.Kind() == "comment" {
				continue
			}
			if field.Kind() != "array_element_initializer" || field.NamedChildCount() != 2 {
				return nil
			}
			key := literal(field.NamedChild(0), src)
			if key == "" {
				return nil
			}
			if cls := ClassLiteral(field.NamedChild(1), src, sc); cls != "" {
				values[key] = cls + "::class"
			} else {
				delete(values, key)
			}
		}
		if rows == 0 {
			columns = values
		} else {
			for key, typ := range columns {
				if merged := MergeTypes(typ, values[key]); merged != "" {
					columns[key] = merged
				} else {
					delete(columns, key)
				}
			}
		}
		rows++
		if len(columns) == 0 {
			return nil
		}
	}
	return columns
}

func forwards(args *tree_sitter.Node, skip uint, params []ParamInfo, src []byte) bool {
	if args == nil || args.NamedChildCount() != skip+uint(len(params)) {
		return false
	}
	for i, p := range params {
		if args.NamedChild(skip+uint(i)).Utf8Text(src) != "$"+p.Name {
			return false
		}
	}
	return true
}

func (ts *TypeSymbol) inferTables(body *tree_sitter.Node, src []byte, sc *FileScope) {
	tables := map[string]map[string]string{}
	methods := map[string]*tree_sitter.Node{}
	for i := uint(0); i < body.NamedChildCount(); i++ {
		node := body.NamedChild(i)
		switch node.Kind() {
		case "const_declaration":
			for j := uint(0); j < node.NamedChildCount(); j++ {
				el := node.NamedChild(j)
				if el.Kind() == "const_element" && el.NamedChildCount() == 2 {
					if columns := classColumns(el.NamedChild(1), src, sc); len(columns) > 0 {
						tables["self::"+el.NamedChild(0).Utf8Text(src)] = columns
					}
				}
			}
		case "method_declaration":
			if name := node.ChildByFieldName("name"); name != nil {
				methods[strings.ToLower(name.Utf8Text(src))] = node.ChildByFieldName("body")
			}
		}
	}
	if len(tables) == 0 {
		return
	}
	for name, block := range methods {
		m := ts.Methods[name]
		if block == nil || m == nil || len(m.Params) != 2 || m.ObjectType != "" {
			continue
		}
		ret := singleReturn(block)
		if ret == nil || ret.Kind() != "scoped_call_expression" {
			continue
		}
		owner, method, args := ret.ChildByFieldName("scope"), ret.ChildByFieldName("name"), ret.ChildByFieldName("arguments")
		if owner == nil || owner.Utf8Text(src) != "self" || method == nil || !forwards(args, 1, m.Params, src) {
			continue
		}
		target := strings.ToLower(method.Utf8Text(src))
		if cols := tables[args.NamedChild(0).Utf8Text(src)]; cols != nil && readsColumn(methods[target], ts.Methods[target], src) {
			m.ClassColumns = cols
		}
	}
}

// Check that the helper assigns $row = $table[$id] (optionally ?? null)
// and returns $row[$key]. Other writes and alternative returns cancel it.
func readsColumn(block *tree_sitter.Node, m *Symbol, src []byte) bool {
	if block == nil || m == nil || len(m.Params) != 3 {
		return false
	}
	var row string
	valid, found := true, false
	walkBody(block, func(n *tree_sitter.Node) {
		switch n.Kind() {
		case "assignment_expression":
			lhs, rhs := n.ChildByFieldName("left"), n.ChildByFieldName("right")
			rhs = optionalSubscript(rhs)
			if row != "" || lhs == nil || lhs.Kind() != "variable_name" || rhs == nil || rhs.NamedChild(0).Utf8Text(src) != "$"+m.Params[0].Name || rhs.NamedChild(1).Utf8Text(src) != "$"+m.Params[1].Name {
				valid = false
				return
			}
			row = lhs.Utf8Text(src)
		case "return_statement":
			v := n.NamedChild(0)
			if row == "" || v == nil || v.Kind() != "subscript_expression" || v.NamedChildCount() != 2 || v.NamedChild(0).Utf8Text(src) != row || v.NamedChild(1).Utf8Text(src) != "$"+m.Params[2].Name {
				valid = false
			}
			found = true
		}
	})
	return valid && found
}
