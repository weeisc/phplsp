package analysis

import (
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

const phase18Types = `<?php
namespace Domain;
interface Left { function left(); function both(): Result; }
interface Right { function right(); }
class Result { public function finish() {} }
class A implements Left {
 public Result $item;
 public function both(): Result {}
 public function left() {}
 private function secret() {}
}
class B {
 public Result $item;
 public function both(): Result {}
 public function right() {}
 public function secret() {}
}
namespace Sample;
use Domain\{A as One, B, Left, Right};
`

func checkPhase18(t *testing.T, src string, positive map[string]string, negative map[string]string) {
	t.Helper()
	withPHP(t, phase18Types+src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		if v.Root.HasError() {
			t.Fatal("invalid fixture")
		}
		for marker, member := range positive {
			p := pos(marker)
			if !hasCompletion(Completion(v, idx, config.PHP82, p), member) || member != "getMessage" && len(Definition(v, idx, p)) == 0 || Hover(v, idx, p) == nil {
				t.Errorf("missing %s at %s", member, marker)
			}
		}
		for marker, member := range negative {
			if hasCompletion(Completion(v, idx, config.PHP82, pos(marker)), member) {
				t.Errorf("unexpected %s at %s", member, marker)
			}
		}
	})
}

func TestPhase18Composite(t *testing.T) {
	src := `
class Holder {
 public One|B $value;
 public function load(): (Left&Right)|B {}
}
/** @param (Left & Right) | B $doc */
function run(One|B|null $v, Left&Right $pair, Holder $h, $doc, One|string $mixed) {
 $v?->both()->finish();
 $v->item->finish();
 $pair->left();
 $pair->right();
 $h->value->both();
 $h->load()->right();
 $doc->right();
 $mixed->left();
}
`
	checkPhase18(t, src, map[string]string{"$v?->": "both", "both()->": "finish", "$v->": "item", "$v->item->": "finish", "$pair->l": "left", "$pair->r": "right", "$h->value->": "both", "$h->load()->": "right", "$doc->": "right"}, map[string]string{"$v?->": "left", "$v->": "secret", "$h->load()->": "left", "$mixed->": "left"})
	withPHP(t, phase18Types+src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, marker := range []string{"$v?->bo", "$v->it", "$doc->ri"} {
			p := pos(marker)
			if d := Definition(v, idx, p); len(d) != 2 || d[0] == d[1] || PrepareRename(v, idx, p, "") != nil {
				t.Errorf("unsafe navigation %s %+v", marker, d)
			}
		}
		if h := Hover(v, idx, pos("$pair->left();\n $pa")); h == nil || !strings.Contains(h.Contents.Value, "Domain\\Left&Domain\\Right") {
			t.Errorf("intersection hover %+v", h)
		}
	})
}

func TestPhase18Narrowing(t *testing.T) {
	checkPhase18(t, `
function check(One|B $v, $unknown, One|B $other, $any){
 if ($v instanceof One && $v->left()) { $v->left(); } else { $v->both(); }
 if ($v instanceof One) { $v->left(); } else { $v->right(); }
 if ($unknown instanceof Left && $unknown instanceof Right) { $unknown->left(); $unknown->right(); }
 if ($any instanceof One || $any instanceof B) { $any->both(); }
 if (!($v instanceof One)) { return; }
 $v->left();
 if ($other instanceof One) throw new \Exception();
 $other->right();
 $other = new One;
 $other->left();
}
function guard($strategy) {
 if (!$strategy instanceof One || !$strategy->left()) {throw new \Exception();}
 $strategy->left();
 $strategy = unknown();
 $strategy->right();
}
function picks(One|B $arg) {
 $arg instanceof One ? $arg->left() : $arg->right();
 if (!($arg instanceof One) || $arg->left()) {}
}
`, map[string]string{
		"&& $v->": "left", "else { $v->r": "right", "$unknown->l": "left", "$unknown->r": "right", "$any->": "both", "return; }\n $v->": "left", "$other->r": "right", "$other->l": "left", "!$strategy->": "left", "}\n $strategy->": "left", ": $arg->": "right", "|| $arg->": "left",
	}, map[string]string{"$any->": "left", "else { $v->": "left", "$other = new One;\n $other->": "right", "unknown();\n $strategy->": "left"})
}

func TestPhase18Branches(t *testing.T) {
	checkPhase18(t, `
function choose($x,$y,One|B $fallback) {
 $old=new One;
 if ($x) { $old=new B; }
 $old->both();
 if($x) {if ($y) {$obj=new One;} else {$obj=new B;}} else {throw new \Exception();}
 $obj->both();
 switch($x) {case 1:case 2:$sel=new One;break;case 3:return;default:$sel=new B;}
 $sel->both();
 try { $task=new B; } catch(\Exception $e) { $task=new One; } finally { logIt(); }
 $task->both();
 $joined=$x ? new One : null;
 $joined?->left();
 $chosen=$fallback ?? new One;
 $chosen->both();
 $stale=new One;
 if($x){$stale=unknown();}
 $stale->left();
 if($x){$partial=new B;}
 $partial->right();
}
`, map[string]string{"$old->": "both", "$obj->": "both", "$sel->": "both", "$task->": "both", "$joined?->": "left", "$chosen->": "both"}, map[string]string{"$old->": "left", "$stale->": "left", "$partial->": "right"})
}

func TestPhase18MorePaths(t *testing.T) {
	checkPhase18(t, `
function more(One|B $source, One|B $guard, $key) {
 $result = match (true) {
  $source instanceof One => $source->left(),
  default => $source->right()
 };
 if ($guard instanceof One) {logIt();} else {return;}
 $guard->left();
 switch($key) {case 1:$found=new One;break;default:return;}
 $found->left();
 try {danger();} catch(\JsonException|\InvalidArgumentException $error){ $error->getMessage(); }
}
`, map[string]string{"=> $source->l": "left", "=> $source->r": "right", "$guard->": "left", "$found->": "left", "$error->": "getMessage"}, map[string]string{})
}

func TestPhase18Nullable(t *testing.T) {
	withPHP(t, phase18Types+`
function pick(One|B|null $nullable) {
 $nullable?->both();
 if ($nullable !== null) { $nullable->both(); }
 if ($nullable instanceof One){ $nullable->left(); }
 if (null === $nullable) return;
 $nullable->both();
}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		if typ := index.NewFileScope().ObjectType("null"); typ != "" {
			t.Error("scalar null as class", typ)
		}
		if h := Hover(v, idx, pos("\n $nulla")); h == nil || !strings.Contains(h.Contents.Value, "|null") {
			t.Errorf("lost null %+v", h)
		}
		for _, marker := range []string{"!== null) { $nulla", "instanceof One){ $nulla", "return;\n $nulla"} {
			if h := Hover(v, idx, pos(marker)); h == nil || strings.Contains(h.Contents.Value, "|null") || !strings.Contains(h.Contents.Value, `Domain\A`) {
				t.Errorf("failed to narrow %s %+v", marker, h)
			}
		}
	})
}
