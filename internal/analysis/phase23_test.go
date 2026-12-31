package analysis

import (
	"context"
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestPhase23Navigation(t *testing.T) {
	src := `<?php
namespace Example;
interface Data {function read(): Data;}
class A implements Data {public function read(): Data {return $this;}}
class B {}
function choose(A|B $item, int $n) {
 $item->unknown();
 $a=new A;
 $a->read();
 echo $n;
}
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		if locs := TypeDefinition(v, idx, pos("\n $ite")); len(locs) != 2 {
			t.Errorf("union: %v", locs)
		}
		if locs := TypeDefinition(v, idx, pos("echo $n")); len(locs) != 0 {
			t.Error(locs)
		}
		if locs := TypeDefinition(v, idx, pos("$a->re")); len(locs) != 1 || locs[0].Range.Start.Line != 2 {
			t.Error(locs)
		}
		if locs := Declaration(v, idx, pos("$a->re")); len(locs) != 1 || locs[0].Range.Start.Line != 2 {
			t.Error(locs)
		}
		if locs := Definition(v, idx, pos("$a->re")); len(locs) != 1 || locs[0].Range.Start.Line != 3 {
			t.Error("ordinary definition changed", locs)
		}
	})
}

func TestPhase23Structure(t *testing.T) {
	src := `<?php
use Example\A;
use Example\B;
// region run
// First
// Second
function run(A $value) {
 $text = '中文😀 ok';
 $value->read();
}
// endregion
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		ctx := context.Background()
		ranges := FoldingRanges(ctx, v, 0)
		if len(ranges) != 4 || ranges[0].Kind != "imports" || ranges[1].Kind != "region" || ranges[2].Kind != "comment" || ranges[3].EndLine != 8 {
			t.Error(ranges)
		}
		if len(FoldingRanges(ctx, v, 2)) != 2 {
			t.Error("range limit")
		}
		for _, enc := range []document.Encoding{document.EncodingUTF8, document.EncodingUTF16} {
			v.Encoding = enc
			off := strings.Index(src, " ok")
			p := v.Lines.PositionFromOffset(off, enc)
			sel := SelectionRanges(v, []lsp.Position{p, {Line: 8, Character: 10}})
			if len(sel) != 2 {
				t.Fatal(sel)
			}
			for _, r := range sel {
				depth := 0
				for ; r != nil; r = r.Parent {
					depth++
					if r.Parent != nil && (r.Range == r.Parent.Range || earlierPosition(r.Range.Start, r.Parent.Range.Start) || earlierPosition(r.Parent.Range.End, r.Range.End)) {
						t.Fatal("non-nested selection", r)
					}
				}
				if depth < 3 {
					t.Error("selection too shallow")
				}
			}
			data := DocumentTokens(ctx, v, idx, true).Data
			var at lsp.Position
			found := map[string]bool{}
			last := 0
			for i := 0; i < len(data); i += 5 {
				if data[i] > 0 {
					at.Character = 0
				}
				at.Line += data[i]
				at.Character += data[i+1]
				end := at
				end.Character += data[i+2]
				a, b := v.Lines.OffsetFromPosition(at, enc), v.Lines.OffsetFromPosition(end, enc)
				if a < last || a >= b {
					t.Fatal("overlap or empty", a, b)
				}
				last = b
				found[EditorTokenTypes[data[i+3]]+":"+src[a:b]] = true
			}
			for _, name := range []string{"method:read", "function:run", "parameter:$value", "variable:$text", "class:A"} {
				if !found[name] {
					t.Error(name, found)
				}
			}
		}
	})
}

func TestPhase23MoveReferences(t *testing.T) {
	src := `<?php
namespace App;
use Old\{User as Person, Other};
use Old\User;
use More\Account;
/** @param User|Person $user User */
function keep(User $user): Person {
 echo 'User'; // User
 return new \Old\User();
}
`
	withPHP(t, src, func(v document.View, idx *index.Index, _ func(string) lsp.Position) {
		withPHP(t, `<?php namespace Old; class User {}`, func(d document.View, _ *index.Index, _ func(string) lsp.Position) {
			d.URI = "file:///Old/User.php"
			idx.UpdateDocument(d)
		})
		moves := map[string]classMove{`old\user`: {`Old\User`, `NewLocation\Account`, "NewLocation", "Account"}}
		edits, ok := moveReferences(context.Background(), v, idx, moves, classMove{})
		if !ok {
			t.Fatal("no edits")
		}
		got := applyEdits(t, v, edits)
		for _, part := range []string{`use NewLocation\Account as Person;`, `use Old\Other;`, `use NewLocation\Account as User;`, "User|Person $user User", "keep(User $user): Person", "echo 'User'; // User", `new \NewLocation\Account()`} {
			if !strings.Contains(got, part) {
				t.Errorf("missing %s in %s", part, got)
			}
		}
	})
}

func TestPhase23BatchMove(t *testing.T) {
	withPHP(t, `<?php
namespace App;
use Domain\Buyer;
use Domain\Seller;
function pair(Buyer $a, Seller $b) {}
`, func(v document.View, idx *index.Index, _ func(string) lsp.Position) {
		moves := map[string]classMove{
			"domain\\buyer":  {"Domain\\Buyer", "A\\Account", "A", "Account"},
			"domain\\seller": {"Domain\\Seller", "B\\Account", "B", "Account"},
		}
		edits, ok := moveReferences(context.Background(), v, idx, moves, classMove{})
		got := applyEdits(t, v, edits)
		if !ok || !strings.Contains(got, "use B\\Account as Seller;") || !strings.Contains(got, "pair(Account $a, Seller $b)") {
			t.Error(got)
		}
	})
}
