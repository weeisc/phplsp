package analysis

import (
	"slices"
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func checkMismatch(t *testing.T, src string, want ...string) {
	t.Helper()
	withPHP(t, src, func(v document.View, idx *index.Index, _ func(string) lsp.Position) {
		var got []string
		for _, d := range FlowDiagnostics(v, idx) {
			code := d.Code.(string)
			if !strings.HasSuffix(code, "-type-mismatch") {
				continue
			}
			a := v.Lines.OffsetFromPosition(d.Range.Start, v.Encoding)
			b := v.Lines.OffsetFromPosition(d.Range.End, v.Encoding)
			got = append(got, strings.TrimSuffix(strings.TrimPrefix(code, "php-"), "-type-mismatch")+":"+src[a:b])
			if d.Severity != lsp.SeverityWarning || !strings.Contains(d.Message, "expected") {
				t.Errorf("bad warning: %+v", d)
			}
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}

func TestMismatchArguments(t *testing.T) {
	checkMismatch(t, `<?php declare(strict_types=1);
 function send(int $id, ?string $note=null, float ...$weights){}
 class Box {
  function __construct(public array $data){}
  function put(bool $ok){}
  static function run(string $id){}
 }
 function f(Box $box, array $values) {
  send(note:null, id:'1');
  send(1,'',2,2.5,'3');
  send(...$values);
  new Box(123);
  $box?->put(0);
  Box::run(false);
  send(/*中文🧪*/ $values);
  $arg=[]; send($arg);
 }
`, "argument:'1'", "argument:'3'", "argument:123", "argument:0", "argument:false", "argument:$values", "argument:$arg")
}

func TestMismatchReturnAndProperty(t *testing.T) {
	checkMismatch(t, `<?php
 class Data {
   public static int $count;
   public string $name = [];
   public function __construct(public ?array $rows) {}
   function find(): array { $this->rows=null; $this->rows=5; self::$count=[]; return 'bad'; }
 }
 function f(): void { $cb=fn(): int => []; $cb2=function():bool{return [];}; return null; }
 function g(): ?int {return;}
 function h(): never {return;}
 function make(): array{return [];}
 function foo(): string{return make();}
 function gen(): Generator {yield 1; return 123;}
`, "property:[]", "property:5", "property:[]", "return:'bad'", "return:[]", "return:[]", "return:null", "return:return;", "return:return;", "return:make()")
}

func TestMismatchWeakAndUnknown(t *testing.T) {
	checkMismatch(t, `<?php
 // declare(strict_types=1);
 function nums(int $x, float $y=0, string $z=null){}
 function f(mixed $anything, int|string $union, $callback): float {
   nums('12', '.3e+1', null); nums(false, 1, 1); nums($union);
   nums('oops'); nums(null); nums($anything);
   $callback([]); unknown([]); nums(...$anything);
   return 1;
 }
 /** @param int $a */
 function documented($a){}
 documented([]);
 function takes(callable $f, iterable $xs, object $o){}
 takes('strlen',[],fn()=>1);
 takes([SomeClass::class,'run'],[1],new stdClass);
`, "argument:'oops'", "argument:null")
}

func TestMismatchClassTypes(t *testing.T) {
	checkMismatch(t, `<?php
 namespace Domain {interface A{} interface B{} class Base implements A{} class Good extends Base implements B{} class Bad{}}
 namespace App {
 use Domain\{Good as Child,Bad};
 function take(\Domain\A&\Domain\B $x, Child|int|null $y){}
 function check(Child $x): \Domain\Base {
  take(new Child, $x); take(new Bad, new Bad);
  return new Bad;
 }
 class Store {
  public Child $item;
  function load(): self { $this->item = new Bad; return $this; }
 }
 }
`, "argument:new Bad", "argument:new Bad", "return:new Bad", "property:new Bad")
}

func TestMismatchConservative(t *testing.T) {
	checkMismatch(t, `<?php
 class Record{function __get($key){} function __call($method,$args){}}
 function typed(array $items){}
 function f(Record $r,$unknown, $on): array {
   $items = 0;
   if ($on) $items = [];
   typed($items);
   typed($r->items); typed($r->query()); typed($unknown);
   return $on ? [] : $unknown;
 }
 function optional(?array $x): array {return $x??[];}
 function gen(): iterable {yield from []; return 1;}
 function broken(): int { $a=;return []; }
`)
}

func TestMismatchBuiltins(t *testing.T) {
	checkMismatch(t, `<?php
 function run(array $arr): array{
  strlen([]); count('text'); implode($arr); implode(',', $arr);
  array_merge([], 2); array_map(null,[],[]);
  trim(null); preg_match('/a/', 'a',$out); $f=strlen(...);
  return strlen('bad');
 }
`, "argument:[]", "argument:'text'", "argument:2", "return:strlen('bad')")
	checkMismatch(t, `<?php declare(strict_types=1); trim(null); strlen(2); strlen('abc');`, "argument:null", "argument:2")
}

func TestMismatchMutationAndBranches(t *testing.T) {
	checkMismatch(t, `<?php declare(strict_types=1);
 class Foo {
 public ?array $items;
 function read(bool $flag): int {
   $this->items ??= 1;
   $x=0; $x.='s'; text($x);
   return $flag ? 'left' : 'right';
 }
 }
 function ints(int $x){}
 function text(string $s){}
 function ref(array &$arr){}
 function test($v){
   $x=1; ref($x);
   ints($v ? [] : 1);
   ints(match ($v) { 1=> 'a', default=>false });
   $cb = strlen(...);text($cb);
 }
`, "property:1", "return:$flag ? 'left' : 'right'", "argument:$x", "argument:match ($v) { 1=> 'a', default=>false }", "argument:$cb")
}

func TestMismatchLoopCursor(t *testing.T) {
	checkMismatch(t, `<?php
 class Api {public string $cursor;}
 function page(Api $api) {
   $cursor=null;
   do {
     if ($cursor) $api->cursor=$cursor;
     $cursor=nextCursor();
   } while ($cursor);
   $api->cursor=null;
 }
`, "property:null")
}

func TestMismatchReceiverAssignment(t *testing.T) {
	checkMismatch(t, `<?php
 class Router {function get(string $path): self{return $this;} function name(string $s){} }
 class Other {function get(array $args){}}
 function routes(Router $router) {
   $router->get('/a')->name('A');
   $router->get([])->name([]);
   $router = new Other;
   $router->get([]);
   $router->get(1);
 }
`, "argument:[]", "argument:[]", "argument:1")
}

func TestMismatchGuardedDecode(t *testing.T) {
	checkMismatch(t, `<?php
 function decode(array $tokenInfo){
  $value=is_string($tokenInfo) ? json_decode($tokenInfo,true) : $tokenInfo;
  if(is_string($tokenInfo) && strlen($tokenInfo)>0){json_decode($tokenInfo);}
  json_decode($tokenInfo);
 }
`, "argument:$tokenInfo")
}

func TestMismatchAcrossFiles(t *testing.T) {
	withPHP(t, `<?php namespace Library;
 use Domain\Dto as Input;
 class Sink { public int $count; public function send(Input $data, int $num):array{return [];} }
 `, func(_ document.View, idx *index.Index, _ func(string) lsp.Position) {
		mgr, err := document.NewManager(document.EncodingUTF16)
		if err != nil {
			t.Fatal(err)
		}
		defer mgr.CloseAll()
		for _, mode := range []string{"0", "1"} {
			uri := "file:///Caller.php"
			mgr.Open(uri, 1, "<?php declare(strict_types="+mode+");"+`
  namespace Domain;
  use Library\Sink;
  class Dto{}
  class Input{}
  function call(Sink $sink):int{
    $sink->count='8';
    $sink->send(new Dto, '9');
    return $sink->send(new Input, 4);
  }`)
			mgr.WithDocument(uri, func(v document.View) {
				idx.UpdateDocument(v)
				got := FlowDiagnostics(v, idx)
				want := 2
				if mode == "1" {
					want = 4
				}
				if len(got) != want {
					t.Errorf("strict=%s: got %+v", mode, got)
				}
			})
			mgr.Close(uri)
		}
	})
}
