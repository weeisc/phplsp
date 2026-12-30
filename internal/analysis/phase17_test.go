package analysis

import (
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestPhase17GenericPipelines(t *testing.T) {
	src := genericSample + `
/**
 * @template T of \Domain\Base
 * @param Box<T> $box
 * @return T
 */
function unbox($box) {return $box->get();}
/**
 * @template T
 * @param iterable<int,T> $items
 * @return T
 */
function head(iterable $items) {}
class ConcreteBox extends UserBox {}
/** @param iterable<int,Person> $items */
function examples(iterable $items) {
 foreach ($items as $it) { $it->greet(); }
 $data = [new Person];
 head($data)->greet();
 collect($items)->first()->greet();
 unbox(new ConcreteBox)->greet();
 users()->map(fn($a)=>$a)->map(fn($b)=>$b)->map(fn($c)=>$c)->map(fn($d)=>$d)->map(fn($e)=>$e)->map(fn($f)=>$f)->map(fn($g)=>$g)->map(fn($h)=>$h)->first()->greet();
 head(users())->greet();
 unbox(new UserBox)->greet();
 users()->firstWhere('id', 3)?->greet();
 users()->reject(fn($x)=>false)->all()[0]->greet();
 users()->map(fn($u)=>new Box($u))->first()->get()->greet();
 users()->map(function ($u) { return new Box($u); })->all()[0]->get()->greet();
 users()->flatMap(fn($u)=>[$u])->first()->greet();
 array_map(fn($u)=>new Box($u), $data)[0]->get()->greet();
 array_values(array_filter($data))[0]->greet();
 array_map(fn($u) => $u->greet(), $data);
 users()->map(fn($u)=>new Other)->first()->greet();
 users()->map(fn($u)=>42)->first()->greet();
 users()->map(function($u){if(rand())return $u;return new Other;})->first()->greet();
}
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, m := range []string{"$it->", "head($data)->", "collect($items)->first()->", "unbox(new ConcreteBox)->", "$h)->first()->", "head(users())->", "unbox(new UserBox)->", "firstWhere('id', 3)?->", "->reject(fn($x)=>false)->all()[0]->", "->map(fn($u)=>new Box($u))->first()->get()->", "})->all()[0]->get()->", "flatMap(fn($u)=>[$u])->first()->", "$data)[0]->get()->", "array_values(array_filter($data))[0]->", "array_map(fn($u) => $u->"} {
			p := pos(m + "gr")
			if d := Definition(v, idx, p); len(d) != 1 || d[0].Range.Start.Line != pos("function greet").Line || !hasCompletion(Completion(v, idx, config.PHP81, p), "greet") {
				t.Error("lost User at", m)
			}
		}
		for _, m := range []string{"new Other)->first()->", "42)->first()->", "return new Other;})->first()->"} {
			if hasCompletion(Completion(v, idx, config.PHP81, pos(m+"gr")), "greet") {
				t.Error("leaked source type at", m)
			}
		}
	})
}

func TestPhase17Recommendations(t *testing.T) {
	src := `<?php
namespace A;
class Invoice {}
namespace Z;
class Invoice {}
namespace App;
use Z\Invoice;
class Base {function findAll(){}}
class Demo extends Base {
 public function findOne($id, $shop, $strict=false){}
 public function find($key){}
 /** @deprecated */
 public function findOld(){}
 public function run($shop) {
  $records = [];
  $recent = 1;
  $fn = function($remote){};
  $this->fin;
  $this->findOne(1,$shop);
  $re;
  $result = new Inv;
  $result = "fore";
  // fore
  fore
 }
}
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		items := func(marker string) []lsp.CompletionItem { return Completion(v, idx, config.PHP81, pos(marker)).Items }
		list := items("->fin")
		if len(list) < 4 || list[0].Label != "find" || list[1].Label != "findOne" || list[2].Label != "findAll" || list[3].Label != "findOld" {
			t.Error("member order", list)
		}
		for _, it := range list {
			if it.Label == "findOne" && it.InsertText != `findOne(${1:\$id}, ${2:\$shop})$0` {
				t.Error("arguments", it.InsertText)
			}
		}
		for _, it := range items("->findOne") {
			if it.Label == "findOne" && strings.Contains(it.InsertText, "(") {
				t.Error("duplicate parentheses")
			}
		}
		vars := items("findOne(1,$shop);\n  $re")
		if len(vars) != 2 || vars[0].Label != "recent" || vars[1].Label != "records" {
			t.Error("lexical scope", vars)
		}
		classes := items("new Inv")
		if len(classes) == 0 || classes[0].Detail != "Z\\Invoice" || len(classes[0].AdditionalTextEdits) != 0 {
			t.Error("imported type", classes)
		}
		blocks := items("\n  fore")
		if len(blocks) == 0 || blocks[0].Label != "foreach" || !strings.Contains(blocks[0].InsertText, `\$records`) {
			t.Error("foreach", blocks)
		}
		for _, m := range []string{`"fore`, "// fore"} {
			if len(items(m)) != 0 {
				t.Error("unexpected completion", m)
			}
		}
	})
}

func TestPhase17Refinements(t *testing.T) {
	src := genericSample + `
function refined() {
 $out=users()->map(function($x){
    $row=new Person;
    if(rand()) { $row->name='a'; return $row; }
    if(rand()) { $row->name='b'; }
    return $row;
 });
 $out->first()->greet();
 $other = new Pers;
 $statuses = [];
 fore;
}
class Handler { public static function run(){ $th; } }
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tc := range [][2]string{{"$out->first()->gr", "greet"}, {"new Pers;\n $statuses = [];\n fore", "foreach"}, {"$other = new Pers", "Person"}} {
			items := Completion(v, idx, config.PHP81, pos(tc[0])).Items
			if len(items) == 0 || items[0].Label != tc[1] {
				t.Error("missing", tc)
				continue
			}
			if tc[1] == "foreach" && !strings.Contains(items[0].InsertText, "$status}") {
				t.Error(items[0].InsertText)
			}
			if tc[1] == "Person" && len(items[0].AdditionalTextEdits) > 0 {
				t.Error("alias import")
			}
		}
		if hasCompletion(Completion(v, idx, config.PHP81, pos("run(){ $th")), "this") {
			t.Error("static this")
		}
	})
}

func TestPhase17SnippetContext(t *testing.T) {
	for _, tc := range [][3]string{
		{"function run(array $payload, string $labels){\n fore\n}", "fore", "$payload}"},
		{"function run($items){\n f\n}", "\n f", "foreach ("},
		{"class Order {\n func\n}", "func", "public function"},
		{"interface Order {\n func\n}", "func", "void};"},
		{"function run(){\n $test = mat;\n}", "mat", "match ("},
		{"function run(){\n $test = fn;\n}", "= fn", "fn ("},
		{"function run(){\n tr\n}", "\n tr", "Throwable"},
	} {
		withPHP(t, "<?php\n"+tc[0], func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
			list := Completion(v, idx, config.PHP81, pos(tc[1]))
			for _, item := range list.Items {
				if item.Kind == lsp.CompletionSnippet && strings.Contains(item.InsertText, tc[2]) {
					return
				}
			}
			t.Errorf("missing %s in %s", tc[2], tc[0])
		})
	}
}
