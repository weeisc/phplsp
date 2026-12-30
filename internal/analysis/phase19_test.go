package analysis

import (
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestPhase19Loops(t *testing.T) {
	checkPhase18(t, `
/** @param array<int, list<One>> $batches */
function loops(array $batches, $flag, $n) {
 $saved = new One;
 foreach ($batches as $batch) {
    foreach ($batch as $item) {
       if (!$flag) continue;
       $saved = new B;
       break;
    }
 }
 $saved->both();
 $curr = new One;
 while ($flag) {
    $curr->both();
    $curr = new B;
 }
 $curr->both();
 $first = new One;
 do { $first = new B; } while ($flag);
 $first->right();
 $last = new One;
 for ($i = 0; $i < $n; $i++) { $last = new B; continue; }
 $last->both();
 $unknown = new One;
 foreach ($batches as $batch) { $unknown = mystery(); }
 $unknown->left();
 $out = [];
 foreach ($batches as $batch) {
    foreach ($batch as &$value) {
       $value->left();
       $out[] = $value;
    }
    unset($value);
 }
 foreach ($out as $entry) { $entry->left(); }
 $zero = new One;
 foreach ($batches as $batch) { $zero = new B; return; }
 $zero->left();
 for ($cursor = new One; $flag; $cursor = new B) { $cursor->both(); }
 while ($next = new One) { $next->left(); }
 $pick = new One;
 while ($flag) {
    $pick->left();
    if ($n) { $pick = new B; break; }
 }
 $pick->both();
}
`, map[string]string{"$saved->": "both", "$curr->": "both", "}\n $curr->": "both", "$first->": "right", "$last->": "both", "$value->": "left", "$entry->": "left", "$zero->": "left", "$cursor->": "both", "$next->": "left", "$pick->": "left", "}\n $pick->": "both"}, map[string]string{"$saved->": "left", "$curr->": "left", "}\n $curr->": "left", "$first->": "left", "$last->": "left", "$unknown->": "left", "$cursor->": "left", "}\n $pick->": "left"})
}

func TestPhase19Generics(t *testing.T) {
	checkPhase18(t, `
/** @template T */
class Pack {
 /** @return T */
 public function read() {}
}
/**
 * @template T
 * @param array<int, list<T>> $nested
 * @return T
 */
function headNested(array $nested) {}
/**
 * @param array<string, list<One|B>> $nested
 * @param Pack<array<int,One|B>> $pack
 * @param \Illuminate\Support\Collection<int,One|B> $rows
 * @param array<int,One|string> $maybe
 */
function run(array $nested, Pack $pack, $rows, array $maybe) {
 foreach ($nested as $group) {
   foreach ($group as $part) {
      $part->both();
      if ($part instanceof B) continue;
      $part->left();
   }
 }
 $pack->read()[0]->both();
 headNested($nested)->both();
 $rows->map(fn($row)=>$row)->first()->both();
 foreach ($maybe as $object) {
    $object->left();
    if (is_string($object)) continue;
    $object->left();
 }
}
`, map[string]string{"$part->": "both", "continue;\n      $part->": "left", "read()[0]->": "both", "headNested($nested)->": "both", "first()->": "both", "continue;\n    $object->": "left"}, map[string]string{"$part->": "left", "$object->": "left", "read()[0]->": "right"})
}

func TestPhase19ScalarGuards(t *testing.T) {
	checkPhase18(t, `
function fetchMaybe(): One|false {}
function test(One|string $value, int|B|null $other, $flag) {
 $value->left();
 if(!is_string($value)) { $value->left(); }
 if(is_object($other)) { $other->right(); }
 $got = fetchMaybe();
 if(false === $got){return;}
 $got->left();
 $it = $flag ? new One : 0;
 if(is_int($it)) return;
 $it->left();
}
`, map[string]string{"{ $value->": "left", "{ $other->": "right", "$got->": "left", "$it->": "left"}, map[string]string{"$value->": "left"})
}

func TestPhase19Hover(t *testing.T) {
	withPHP(t, phase18Types+`
/** @return array<int, array<string, int|string>> */
function dataset(): array {}
/** @param list<array<string,mixed>> $records */
function dedupe(array $records){
 $unique=[];
 foreach($records as $record){
   if(empty($record)) continue;
   $unique[]=$record;
 }
 return $unique;
}
/** @param array|string|null $pages */
function sample($pages, $flag) {
 foreach (dataset() as $case) {
   $id = $case['id'];
   if (is_int($id)) { echo $id; } else { echo $id; }
 }
 if (is_array($pages) && count($pages)) {}
 elseif (is_string($pages)) { echo $pages; }
 $var = $flag ? new One : false;
 if ($var === false) return;
 $var->left();
}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for marker, want := range map[string]string{"as $rec": "array<mixed>", "return $uniq": "array<array<mixed>>", "as $cas": "array<int|string>", "$id = $cas": "array<int|string>", "is_int($i": "int|string", "{ echo $i": "int", "else { echo $i": "string", "count($pag": "array", "echo $pag": "string", "if ($va": "Domain\\A|false", "return;\n $va": "Domain\\A"} {
			h := Hover(v, idx, pos(marker))
			if h == nil || !strings.Contains(h.Contents.Value, "\n"+want+" $") {
				t.Errorf("%s want %s got %+v", marker, want, h)
			}
		}
	})
}

func TestPhase19ContainerPaths(t *testing.T) {
	checkPhase18(t, `
/** @param array<One>|array<B> $groups */
function groups($groups, $flag) {
 foreach ($groups as $item) { $item->both(); }
 foreach ([new One,new B] as $value) { $value->both(); }
 $out=[];
 foreach($groups as $ignored){
    if($flag){$out[]=new One;}else{$out[]=new B;}
 }
 foreach ($out as $row) { $row->both(); }
 $prev = new One;
 foreach ([new B] as $prev) { $prev->right(); }
 $prev->both();
}
/** @param \Illuminate\Support\Collection<int,One>|false $data */
function maybe($data) {
 if ($data instanceof \Illuminate\Support\Collection) {
  $data->first()->left();
 }
}
`, map[string]string{"$item->": "both", "$value->": "both", "$row->": "both", "$prev->r": "right", "$prev->b": "both", "$data->first()->": "left"}, map[string]string{"$row->": "left", "}\n $prev->": "left"})
}
func TestPhase19ShadowedGuard(t *testing.T) {
	checkPhase18(t, `
function is_string($unused){return false;}
function shadow(One|string $arg) {
 if(!is_string($arg)){ $arg->left(); }
 if(!\is_string($arg)){ $arg->left(); }
}
`, map[string]string{"\\is_string($arg)){ $arg->": "left"}, map[string]string{"!is_string($arg)){ $arg->": "left"})
}
