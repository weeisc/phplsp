package analysis

import (
	"bytes"
	"cmp"
	"slices"
	"strings"

	tree_sitter "github.com/tree-sitter/go-tree-sitter"

	"github.com/weeisc/phplsp/internal/index"
)

type fieldWrite struct {
	key      string
	typ      string
	optional bool
	call     *callWrite
	stmt     *tree_sitter.Node
}

// A simple local or known offset denotes a stable location. Normalize
// quotes so writes to $a['id'] and reads of $a["id"] share the same cell.
func (r *typeResolver) location(n *tree_sitter.Node) string {
	if n.Kind() == "variable_name" {
		return n.Utf8Text(r.src)
	}
	if n.Kind() == "subscript_expression" && n.NamedChildCount() == 2 && n.NamedChild(0).Kind() == "variable_name" {
		if key := r.singleKey(n.NamedChild(1)); key != "" {
			return n.NamedChild(0).Utf8Text(r.src) + "[" + key + "]"
		}
	}
	return ""
}

type blockEffects struct {
	shared *tree_sitter.Node
	fields []fieldWrite
	call   *callWrite
	alias  *string // Non-nil if path analysis resolved the binding, even if the type is unknown.
}

// Track storage shared by explicit =& bindings in one statement list.
// Rebinding and unset detach only the named handle. Normal assignments
// update the shared cell; an ordinary value copy never aliases it.
func (r *typeResolver) blockWrites(before *tree_sitter.Node, name string, depth int) blockEffects {
	block := before.Parent()
	if block == nil || block.Kind() != "compound_statement" && block.Kind() != "program" {
		return blockEffects{}
	}
	prefix := r.src[block.StartByte():before.StartByte()]
	slot := name + "["
	if !bytes.Contains(prefix, []byte(name)) {
		return blockEffects{}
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
	if !refs && !possibleArgument(prefix, name) && (!bytes.Contains(prefix, []byte(slot)) || !bytes.Contains(prefix, []byte("unset")) && !hasOffsetAssignment(prefix)) {
		return blockEffects{}
	}
	if refs {
		if t, ok := r.branchAliases(block, before, name, depth); ok {
			return blockEffects{alias: &t}
		}
	}
	type cell struct {
		write *tree_sitter.Node
		call  *callWrite
	}
	cells := map[string]*cell{}
	var keys []string
	var updates []fieldWrite
	clearOffsets := func() {
		for _, k := range keys {
			delete(cells, k)
		}
		keys = nil
		updates = nil
	}
	filter := name
	if refs {
		filter = "$"
	}
	for i := uint(0); i < block.NamedChildCount(); i++ {
		stmt := block.NamedChild(i)
		if stmt.StartByte() >= before.StartByte() {
			break
		}
		if i >= 256 {
			return blockEffects{}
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
				cells[key] = &cell{write: stmt}
			}
			continue
		}
		if stmt.Kind() != "expression_statement" {
			continue
		}
		a := stmt.NamedChild(0)
		for _, w := range r.callWrites(a, filter, depth) {
			k := r.location(w.arg)
			if k == "" {
				continue
			}
			if k == name {
				clearOffsets()
			}
			if cells[k] == nil {
				if strings.HasPrefix(k, slot) {
					keys = append(keys, k)
				} else if k != name && !refs {
					continue
				}
				cells[k] = &cell{}
			}
			cells[k].write = stmt
			cells[k].call = &w
		}
		if a == nil || a.Kind() != "assignment_expression" && a.Kind() != "reference_assignment_expression" && a.Kind() != "augmented_assignment_expression" {
			continue
		}
		left, right := a.ChildByFieldName("left"), a.ChildByFieldName("right")
		if left == nil || right == nil {
			continue
		}
		key := r.location(left)
		if key == "" && left.Kind() == "subscript_expression" && left.NamedChildCount() == 2 && left.NamedChild(0).Utf8Text(r.src) == name {
			// A write to one possible offset cannot replace every candidate.
			// An empty key set may affect any existing field.
			for _, possible := range strings.Split(r.keys(left.NamedChild(1), depth+1), "|") {
				updates = append(updates, fieldWrite{key: possible, stmt: stmt, optional: true})
			}
		}
		if key == "" {
			continue
		}
		if key == name {
			clearOffsets()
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
			c.call = nil
		} else if strings.HasPrefix(key, slot) {
			cells[key] = &cell{write: stmt}
		}
	}
	dynamic := len(updates) > 0
	for _, k := range keys {
		if c := cells[k]; c != nil && c.write != nil {
			updates = append(updates, fieldWrite{key: k[len(slot) : len(k)-1], stmt: c.write, call: c.call})
		}
	}
	if dynamic {
		slices.SortStableFunc(updates, func(a, b fieldWrite) int { return cmp.Compare(a.stmt.StartByte(), b.stmt.StartByte()) })
	}
	if c := cells[name]; c != nil {
		return blockEffects{shared: c.write, fields: updates, call: c.call}
	}
	return blockEffects{fields: updates}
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
		if w.stmt != nil && w.stmt.Kind() == "unset_statement" {
			if at < len(fields) {
				fields = append(fields[:at], fields[at+1:]...)
			}
			continue
		}
		f := index.ShapeField{Key: w.key, Type: w.typ, Optional: w.optional}
		if w.call != nil {
			f.Type = r.outputType(*w.call, depth+1)
		} else if w.stmt != nil {
			if a := w.stmt.NamedChild(0); a != nil && a.Kind() == "assignment_expression" {
				f.Type = r.assignmentType(a, "", depth+1)
			}
		}
		if f.Type == "" {
			f.Type = "mixed"
		}
		if w.key == "" {
			for i := range fields {
				fields[i].Type = index.MergeTypes(fields[i].Type, f.Type)
			}
			continue
		}
		if at < len(fields) {
			if w.optional {
				f.Type = index.MergeTypes(fields[at].Type, f.Type)
				f.Optional = fields[at].Optional
			}
			fields[at] = f
		} else {
			fields = append(fields, f)
		}
	}
	return index.ShapeType(fields)
}
