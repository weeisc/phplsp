package analysis

import (
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestPhase20Jumps(t *testing.T) {
	checkPhase18(t, `
function jumps($flag, $again) {
 $exit=new One;
 while($flag){
   do { $exit=new B; break 2; } while($again);
   $exit=new One;
 }
 $exit->both();
 $cycle=new One;
 while($flag) {
   $cycle->both();
   do { $cycle=new B; continue 2; } while($again);
   $cycle=new One;
 }
 $cycle->both();
 $switch=new One;
 while($flag) {
    switch($again){case 1: $switch=new B; break 2; default:break;}
    $switch=new One;
 }
 $switch->both();
 $deep=new One;
 while($flag){ do { switch($again){default:$deep=new B;break 3;} } while ($again); $deep=new One; }
 $deep->both();
 $before=new One;
 while($flag) {
   $before->left();
   do { $before=new B; break 2; } while($again);
 }
}
`, map[string]string{"$exit->": "both", "$cycle->": "both", "}\n $cycle->": "both", "$switch->": "both", "$before->": "left", "$deep->": "both"}, map[string]string{"$exit->": "left", "$cycle->": "left", "}\n $cycle->": "left", "$switch->": "left", "$deep->": "left"})
}

func TestPhase20Iteration(t *testing.T) {
	checkPhase18(t, `
function shift($ok) {
 $a=new One;
 $b=new One;
 $c=new One;
 while($ok) {
    $a->both();
    $a=$b;
    $b=$c;
    $c=new B;
 }
 $a->both();
 $b->both();
}
class Start { public Next $next; function start(){} function common(){} }
class Next { public End $next; function common(){} function early(){} }
class End { public End $next; function common(){} }
function walk($ok) {
 $cursor=new Start;
 do { $cursor=$cursor->next; } while($ok);
 $cursor->common();
}
`, map[string]string{"$a->": "both", "}\n $a->": "both", "$b->": "both", "$cursor->": "common"}, map[string]string{"$a->": "left", "}\n $a->": "left", "$b->": "left", "$cursor->": "early"})
}

func TestPhase20Aliases(t *testing.T) {
	checkPhase18(t, `
class Box { public One $item; }
function aliases(Box $box) {
 $base=new One;
 $alias =& $base;
 $alias->left();
 $third=&$alias;
 $base=new B;
 $third->right();
 $third=new One;
 $base->left();
 $alias =& $box->item;
 $alias->left();
 $base=new B;
 $alias->left();
 unset($alias);
 $alias->right();
 $third->right();
 $third=new One;
 $base->left();
 $slot=['obj'=>new One];
 $ref=&$slot['obj'];
 $ref->left();
 $ref=new B;
 $slot['obj']->right();
 $orig=new One;
 $copy=$orig;
 $copy=new B;
 $orig->left();
}
`, map[string]string{"$alias->": "left", "$third->": "right", "$third=new One;\n $base->": "left", "$box->item;\n $alias->": "left", "$base=new B;\n $alias->": "left", "$ref->": "left", "$slot['obj']->": "right", "$orig->": "left"}, map[string]string{"$third->": "left", "unset($alias);\n $alias->": "left", "$slot['obj']->": "left", "$orig->": "right"})
}

func TestPhase20Shapes(t *testing.T) {
	src := `
/**
 * @return array{
 *    rows: list<array{user: One, 'fallback'?: B, code: int|string}>,
 *    pair: array{One, B},
 *    notice?: string
 * }
 */
function data(): array {}
/** @param array{id:int, item?: One, nested: array{obj:B}} $args */
function shapes(array $args) {
 $args['item']?->left();
 $args['nested']['obj']->right();
 $payload=data();
 foreach($payload['rows'] as $row) {
   $row['user']->left();
   $row['fallback']?->right();
   $row['missing']->left();
 }
 $payload['pair'][1]->right();
 $local=['a'=>new One,'b'=>new B];
 $local['a']->left();
 $local['b']->right();
 $local['b']=new One;
 $local['b']->left();
 $local['no']->left();
 $local[$unknown]->left();
}
`
	checkPhase18(t, src, map[string]string{"['item']?->": "left", "['obj']->": "right", "['user']->": "left", "['fallback']?->": "right", "[1]->": "right", "['a']->": "left", "['b']->": "right", "One;\n $local['b']->": "left"}, map[string]string{"['missing']->": "left", "['no']->": "left", "['a']->": "right", "[$unknown]->": "left"})
	withPHP(t, phase18Types+src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for marker, want := range map[string]string{"$args['i": "item", "['nested']['o": "obj", "$row['u": "user", "$local['a": "a"} {
			if !hasCompletion(Completion(v, idx, config.PHP82, pos(marker)), want) {
				t.Errorf("no key %s at %s", want, marker)
			}
		}
		for marker, want := range map[string]string{"$args['it": "Domain\\A", "$row['fal": "Domain\\B", "['nested']['ob": "Domain\\B"} {
			h := Hover(v, idx, pos(marker))
			if h == nil || !strings.Contains(h.Contents.Value, want) {
				t.Errorf("no field hover at %s: %+v", marker, h)
			}
		}
	})
}

func TestPhase20UpdatedFields(t *testing.T) {
	src := `
/** @param list<array{0:One,1:B}> $pairs */
function fields(array $pairs) {
 foreach($pairs as [$left,$right]) { $left->left(); $right->right(); }
 $row = [];
 $row['added'] = new One;
 $row["added"]->left();
 $ref = &$row['added'];
 $ref = new B;
 $row["added"]->right();
 $copy=$row;
 unset($row['added']);
 $row['added']->right();
 $copy['added']->right();
}
`
	checkPhase18(t, src, map[string]string{"$left->": "left", "$right->": "right", "One;\n $row[\"added\"]->": "left", "B;\n $row[\"added\"]->": "right", "$copy['added']->": "right"}, map[string]string{"unset($row['added']);\n $row['added']->": "right"})
	withPHP(t, phase18Types+src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for marker, want := range map[string]string{"One;\n $row[\"ad": "Domain\\A", "B;\n $row[\"ad": "Domain\\B", "$copy['ad": "Domain\\B"} {
			p := pos(marker)
			if !hasCompletion(Completion(v, idx, config.PHP82, p), "added") {
				t.Errorf("missing key at %s", marker)
			}
			if h := Hover(v, idx, p); h == nil || !strings.Contains(h.Contents.Value, want) {
				t.Errorf("stale field at %s %+v", marker, h)
			}
		}
	})
}
