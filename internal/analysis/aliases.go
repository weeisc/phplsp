package analysis

import (
	"bytes"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/index"
)

type fieldWrite struct {
	key  string
	stmt *tree_sitter.Node
}

// A simple local or literal offset denotes a stable location. Normalize
// quotes so writes to $a['id'] and reads of $a["id"] share the same cell.
func (r *typeResolver) location(n *tree_sitter.Node) string {
	if n.Kind() == "variable_name" {
		return n.Utf8Text(r.src)
	}
	if n.Kind() == "subscript_expression" && n.NamedChildCount() == 2 && n.NamedChild(0).Kind() == "variable_name" {
		if key := literalKey(n.NamedChild(1), r.src); key != "" {
			return n.NamedChild(0).Utf8Text(r.src) + "[" + key + "]"
		}
	}
	return ""
}

// Track storage shared by explicit =& bindings in one statement list.
// Rebinding and unset detach only the named handle. Normal assignments
// update the shared cell; an ordinary value copy never aliases it.
func (r *typeResolver) blockWrites(before *tree_sitter.Node, name string) (*tree_sitter.Node, []fieldWrite) {
	block := before.Parent()
	if block == nil || block.Kind() != "compound_statement" && block.Kind() != "program" {
		return nil, nil
	}
	prefix := r.src[block.StartByte():before.StartByte()]
	slot := name + "["
	if !bytes.Contains(prefix, []byte(name)) {
		return nil, nil
	}
	// Most array accesses are reads. Avoid rescanning a large block for them.
	refs := false
	for rest := prefix; len(rest) > 0; {
		i := bytes.IndexByte(rest, '&')
		if i < 0 {
			break
		}
		if bytes.HasSuffix(bytes.TrimRight(rest[:i], " \r\n\t"), []byte("=")) {
			refs = true
			break
		}
		rest = rest[i+1:]
	}
	if !refs && (!bytes.Contains(prefix, []byte(slot)) || !bytes.Contains(prefix, []byte("unset")) && !hasOffsetAssignment(prefix)) {
		return nil, nil
	}
	type cell struct{ write *tree_sitter.Node }
	cells := map[string]*cell{}
	var keys []string
	for i := uint(0); i < block.NamedChildCount(); i++ {
		stmt := block.NamedChild(i)
		if stmt.StartByte() >= before.StartByte() {
			break
		}
		if i >= 256 {
			return nil, nil
		}
		if stmt.Kind() == "unset_statement" {
			for j := uint(0); j < stmt.NamedChildCount(); j++ {
				key := r.location(stmt.NamedChild(j))
				if key == "" {
					continue
				}
				if strings.HasPrefix(key, slot) && cells[key] == nil {
					keys = append(keys, key)
				}
				cells[key] = &cell{stmt}
			}
			continue
		}
		if stmt.Kind() != "expression_statement" {
			continue
		}
		a := stmt.NamedChild(0)
		if a == nil || a.Kind() != "assignment_expression" && a.Kind() != "reference_assignment_expression" && a.Kind() != "augmented_assignment_expression" {
			continue
		}
		left, right := a.ChildByFieldName("left"), a.ChildByFieldName("right")
		if left == nil || right == nil {
			continue
		}
		key := r.location(left)
		if key == "" {
			continue
		}
		if key == name {
			for _, k := range keys {
				delete(cells, k)
			}
			keys = nil
		}
		if strings.HasPrefix(key, slot) && cells[key] == nil {
			keys = append(keys, key)
		}
		if a.Kind() == "reference_assignment_expression" {
			target := r.location(right)
			if target == "" {
				cells[key] = &cell{}
				continue
			}
			if cells[target] == nil {
				if strings.HasPrefix(target, slot) {
					keys = append(keys, target)
				}
				cells[target] = &cell{}
			}
			cells[key] = cells[target]
		} else if c := cells[key]; c != nil {
			c.write = stmt
		} else if strings.HasPrefix(key, slot) {
			cells[key] = &cell{stmt}
		}
	}
	var updates []fieldWrite
	for _, k := range keys {
		if c := cells[k]; c != nil && c.write != nil {
			updates = append(updates, fieldWrite{k[len(slot) : len(k)-1], c.write})
		}
	}
	if c := cells[name]; c != nil {
		return c.write, updates
	}
	return nil, updates
}

func hasOffsetAssignment(src []byte) bool {
	for len(src) > 0 {
		i := bytes.IndexByte(src, ']')
		if i < 0 {
			break
		}
		src = bytes.TrimLeft(src[i+1:], " \t\r\n")
		if len(src) > 0 && (src[0] == '=' || len(src) > 1 && src[1] == '=') {
			return true
		}
	}
	return false
}

func (r *typeResolver) updateFields(typ string, writes []fieldWrite, depth int) string {
	if len(writes) > 32 || depth >= 48 || r.remaining <= 0 {
		return ""
	}
	fields := index.ShapeFields(typ)
	if len(fields) == 0 && typ != "" && typ != "array" {
		return typ
	}
	for _, w := range writes {
		at := 0
		for at < len(fields) && fields[at].Key != w.key {
			at++
		}
		if w.stmt.Kind() == "unset_statement" {
			if at < len(fields) {
				fields = append(fields[:at], fields[at+1:]...)
			}
			continue
		}
		f := index.ShapeField{Key: w.key, Type: "mixed"}
		a := w.stmt.NamedChild(0)
		if a.Kind() == "assignment_expression" {
			if t := r.assignmentType(a, "", depth+1); t != "" {
				f.Type = t
			}
		}
		if at < len(fields) {
			fields[at] = f
		} else {
			fields = append(fields, f)
		}
	}
	return index.ShapeType(fields)
}
