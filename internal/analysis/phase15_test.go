package analysis

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestPhase15HierarchyAndLenses(t *testing.T) {
	src := `<?php
namespace App;
interface Contract { function work(); }
trait Shared {}
abstract class Base implements Contract { use Shared; }
class Worker extends Base {
 function work(){ helper(); }
 function go(){ $this->work(); $this?->work(); $cb=$this->work(...); }
}
class Other {function work(){} function test(){ $this->work(); }}
function helper(){ (new Worker)->work(); }
function make(Worker $employee){ $employee->go(); }
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		ctx := context.Background()
		open := map[string][]byte{v.URI: v.Src}
		at := func(s string, types bool) lsp.HierarchyItem {
			t.Helper()
			items := PrepareHierarchy(v, idx, pos(s), types)
			if len(items) != 1 {
				t.Fatalf("prepare %s: %+v", s, items)
			}
			return items[0]
		}
		worker := at("$empl", true)
		base := TypeHierarchy(ctx, idx, worker, false)
		if len(base) != 1 || base[0].Name != "Base" {
			t.Fatalf("bases %+v", base)
		}
		if parents := TypeHierarchy(ctx, idx, base[0], false); len(parents) != 2 {
			t.Errorf("parents %+v", parents)
		}
		if sub := TypeHierarchy(ctx, idx, at("interface Contr", true), true); len(sub) != 1 || sub[0].Name != "Base" {
			t.Errorf("indirect subclasses %+v", sub)
		}
		work := at("class Worker extends Base {\n function wor", false)
		incoming := CallHierarchy(ctx, idx, work, true, v.Encoding, open)
		if len(incoming) != 2 || incoming[0].From.Name != "go" || len(incoming[0].FromRanges) != 2 || incoming[1].From.Name != "helper" {
			t.Errorf("incoming %+v", incoming)
		}
		outgoing := CallHierarchy(ctx, idx, at("function go", false), false, v.Encoding, open)
		if len(outgoing) != 1 || outgoing[0].To.Name != "work" || len(outgoing[0].FromRanges) != 2 {
			t.Errorf("outgoing %+v", outgoing)
		}
		work.URI = "file:///Stale.php"
		if got := CallHierarchy(ctx, idx, work, true, v.Encoding, open); len(got) != 0 {
			t.Error("stale item")
		}
		seen := map[string]bool{}
		for _, lens := range CodeLenses(v, idx) {
			if lens.Range.Start.Line != pos("interface Contr").Line || lens.Range.Start.Character != pos("interface ").Character {
				continue
			}
			result := ResolveLens(ctx, lens, v, idx, open)
			if result.Command == nil || !strings.HasPrefix(result.Command.Title, "1 ") {
				t.Errorf("lens %+v", result.Command)
			}
			seen[lens.Data.Kind] = true
			lens.Data.Version++
			if ResolveLens(ctx, lens, v, idx, open).Command != nil {
				t.Error("resolved stale lens")
			}
		}
		if len(seen) != 2 {
			t.Errorf("missing lenses %+v", seen)
		}
	})
}

func TestPhase15SemanticTokens(t *testing.T) {
	src := `<?php
// 中文😀 TODO: fixme todo_item NOTODO
$s = 'TODO /fake/i';
/** FIXME */
preg_match(pattern: '/^(?:中文😀[A-Z]+|\\d{1,3})$/iu', subject:$s);
preg_replace(['#x+#', '{y*}'], 'FIXME', $s);
$regex='/a+/';
preg_match($regex, $s);
preg_match("/$s/", $s);
preg_match('/incomplete', $s);
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, enc := range []document.Encoding{document.EncodingUTF16, document.EncodingUTF8} {
			v.Encoding = enc
			data := SemanticTokens(context.Background(), v, idx).Data
			var at lsp.Position
			var actual []string
			last := 0
			for i := 0; i < len(data); i += 5 {
				if data[i] != 0 {
					at.Character = 0
				}
				at.Line += data[i]
				at.Character += data[i+1]
				end := at
				end.Character += data[i+2]
				a, b := v.Lines.OffsetFromPosition(at, enc), v.Lines.OffsetFromPosition(end, enc)
				if a < last || b <= a || data[i+3] >= uint32(len(EditorTokenTypes)) {
					t.Fatal("invalid span", a, b)
				}
				last = b
				actual = append(actual, src[a:b])
			}
			if got := strings.Join(actual, " "); got != `TODO fixme FIXME / ^ (?: [A-Z] + | \\d {1,3} ) $ / i u # + # { * } / + /` {
				t.Errorf("%s tokens %s", enc, got)
			}
		}
	})
	withPHP(t, `<?php namespace App; function preg_match($p,$s){} preg_match('/a*/','s');`, func(v document.View, idx *index.Index, _ func(string) lsp.Position) {
		if got := SemanticTokens(context.Background(), v, idx); len(got.Data) != 0 {
			t.Error("shadowed preg_match", got)
		}
	})
}

func TestPhase15ClosedAndUnsavedCallers(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default()
	cfg.RootPath = root
	idx := index.New(cfg, document.EncodingUTF16)
	methods := filepath.Join(root, "Helper.php")
	caller := filepath.Join(root, "Caller.php")
	for p, src := range map[string]string{
		methods: "<?php namespace Library; function calculate(){}",
		caller:  "<?php namespace App; use function Library\\calculate as run; function oldCaller(){run();}",
	} {
		if err := os.WriteFile(p, []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if n := idx.IndexWorkspace(); n != 2 {
		t.Fatal(n)
	}
	target := idx.FindFunction([]string{"Library\\calculate"})
	if target == nil {
		t.Fatal("missing target")
	}
	item := hierarchyItem(target)
	ctx := context.Background()
	incoming := func(open map[string][]byte) []lsp.CallEdge {
		return CallHierarchy(ctx, idx, item, true, document.EncodingUTF16, open)
	}
	if edges := incoming(nil); len(edges) != 1 || edges[0].From.Name != "oldCaller" {
		t.Fatalf("disk %+v", edges)
	}
	mgr, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.CloseAll()
	uri := config.PathToURI(caller)
	mgr.Open(uri, 2, "<?php namespace App; function fresh(){ \\Library\\calculate(); }")
	mgr.WithDocument(uri, idx.UpdateDocument)
	if edges := incoming(mgr.OpenSnapshots()); len(edges) != 1 || edges[0].From.Name != "fresh" {
		t.Fatalf("buffer %+v", edges)
	}
	for i := 0; i < 65; i++ {
		file := config.PathToURI(filepath.Join(root, fmt.Sprintf("Other%d.php", i)))
		mgr.Open(file, 1, "<?php // calculate")
		mgr.WithDocument(file, idx.UpdateDocument)
	}
	mgr.Open(target.URI, 1, "<?php namespace Library; function calculate(){}")
	mgr.WithDocument(target.URI, func(v document.View) {
		lens := ResolveLens(ctx, CodeLenses(v, idx)[0], v, idx, nil)
		if lens.Command == nil || lens.Command.Title != "查找引用" {
			t.Fatal("common names must not produce partial counts", lens)
		}
	})
}
