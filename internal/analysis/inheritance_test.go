package analysis

import (
	"slices"
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func checkInheritance(t *testing.T, src string, want ...string) {
	t.Helper()
	withPHP(t, "<?php "+src, func(v document.View, idx *index.Index, _ func(string) lsp.Position) {
		var got []string
		for _, d := range SemanticDiagnostics(v, idx, config.PHP83) {
			a := v.Lines.OffsetFromPosition(d.Range.Start, v.Encoding)
			b := v.Lines.OffsetFromPosition(d.Range.End, v.Encoding)
			if d.Source != "phplsp" || d.Severity != lsp.SeverityError || d.Message == "" {
				t.Errorf("bad diagnostic %+v", d)
			}
			got = append(got, strings.TrimPrefix(d.Code.(string), "php-")+":"+string(v.Src[a:b]))
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
	})
}

func TestInheritanceMembers(t *testing.T) {
	checkInheritance(t, `
 class ParentType{
  final function locked(){}
  private function hidden(int $value){}
  protected function visible(){}
  static function mode(){}
  function __construct(int $id){}
  function &ref(){}
  function ordinary(){}
 }
 abstract class Child extends ParentType {
  function locked(){}
  static function hidden(){}
  private function visible(){}
  function mode(){}
  private function __construct(){}
  function ref(){}
  abstract function ordinary();
 }
 `, "override-final:locked", "override-incompatible:visible", "override-incompatible:mode", "override-incompatible:ref", "override-incompatible:ordinary")
}

func TestInheritanceSignature(t *testing.T) {
	checkInheritance(t, `
 interface Contract{
  function a(int $n=3);
  function b($x,$y=null);
  function c(&$x);
  function d(string ...$s);
  function e(int $x, string $y);
  function f();
  function g($x);
  function h():mixed;
  function j(): void;
 }
 class Impl implements Contract{
  function a(int $n){}
  function b($x){}
  function c($x){}
  function d(string $s=''){}
  function e(...$args){}
  function f($required){}
  function g(mixed $renamed,$more=null){}
  function h(){}
  function j():never {throw new Exception;}
 }
 `, "override-incompatible:a", "override-incompatible:b", "override-incompatible:c", "override-incompatible:d", "override-incompatible:f", "override-incompatible:h")
}

func TestInheritanceVariance(t *testing.T) {
	checkInheritance(t, `
 interface A {} interface B {}
 class Animal implements A{} class Dog extends Animal implements B{}
 class P {
  function good(Dog $in): Animal {}
  function bad(Animal $in): Dog {}
  function widened(?string $n): int {}
  function narrowed(int|string $n):?string {}
  function result():static {}
  function copy():self {}
  function both(A&B $x): A {}
  function many(array $x): iterable {}
  function nullable(int $n=null):bool{}
  function unknown():VendorBase{}
 }
 class X extends P {
  function good(Animal $x):Dog {}
  function bad(Dog $in):Animal {}
  function widened(string $n):int {}
  function narrowed(mixed $n):string {}
  function result():self {}
  function copy():static {}
  function both(A $x): A&B {}
  function many(iterable $x):array {}
  function nullable(?int $n=null):false{}
  function unknown():External {}
 }
 `, "override-incompatible:bad", "override-incompatible:widened", "override-incompatible:result")
}

func TestInheritanceMissing(t *testing.T) {
	checkInheritance(t, `
 interface Reader { function read(string $input):array; }
 interface More extends Reader { function save(); }
 abstract class Root implements More {abstract protected function helper();}
 trait Writes {function SAVE() {}}
 class Bad extends Root { use Writes; }
 class Good extends Root {use Writes; function read($x):array{} protected function helper(){}}
 class Partial implements Reader {public function __call($name,$args){}}
 class Wrong implements Reader {protected function read(string $input):array{}}
 class Broken {abstract function todo();}
 class Factory {function open(){new Root;new Reader();new Good();}}
 `, "abstract-method-missing:Bad", "abstract-method-missing:Bad", "abstract-method-missing:Partial", "override-incompatible:read", "abstract-method-missing:todo", "abstract-instantiation:Root", "abstract-instantiation:Reader")
}

func TestInheritanceTraits(t *testing.T) {
	checkInheritance(t, `
 interface Run {function run(int $n);}
 trait Task { abstract protected function hook(string $s); function run($n){} }
 class Good implements Run { use Task; private function hook($s){} }
 class Missing { use Task; }
 trait Other {function work(int $n){}}
 class Aliased implements Run {use Other{work as run;}}
 class ParentType {function run(int $n){}}
 class Inherited extends ParentType implements Run {}
 class BadParent {protected function run(int $n){}}
 class InheritedBad extends BadParent implements Run {}
 class Base {function run(int $n){}}
 trait Conflict {function run(string $s){}}
 class Imported extends Base {use Conflict;}
 `, "abstract-method-missing:Missing", "override-incompatible:InheritedBad", "override-incompatible:Imported")
}

func TestInheritanceOverride(t *testing.T) {
	checkInheritance(t, `
 namespace Lib {
 use Override as Check;
 class Root {private function secret(){} function good(){}}
 trait Local {function local(){} abstract function needed();}
 class C extends Root {use Local;
 #[Check] function secret(){}
 #[\Override] function local(){}
 #[Check] function needed(){}
 #[Check] function good(){}
 #[Check] function missing(){}
 }
 class Solo {#[\Override] function noBase(){}}
 interface A {function work();}
 interface B extends A { #[\Override] function work(); #[\Override] function typo();}
 class ExternalChild extends Unknown implements A { #[\Override] function vendor(){} }
 }
 namespace Other {use Custom\Override; class Base{} class Child extends Base {#[Override] function noCheck(){}}}
 `, "override-missing:secret", "override-missing:local", "override-missing:missing", "override-missing:noBase", "override-missing:typo")
}

func TestInheritanceLaravelAndIncomplete(t *testing.T) {
	checkInheritance(t, `
 interface Handler {function handle();}
 abstract class Base implements Handler {}
 class Vendor extends Missing implements Handler{}
 class UnknownTrait implements Handler{use MissingTrait;}
 /** @method void handle() */
 class Magic implements Handler {function __call($n,$args){}}
 class Worker extends Base{public function HANDLE(){}}
 class Typed extends Base {public function handle($x=null){}}
 class Broken implements Handler { public function handle( }
 `, "abstract-method-missing:Magic")
}

func TestInheritanceBuiltinImplementations(t *testing.T) {
	checkInheritance(t, `
 class ApiException extends RuntimeException {}
 class AppError extends Error {}
 class Clock extends DateTimeImmutable{}
 class Bad extends Exception { public function getCode(){} }
 class Missing implements Countable{}
 class Bag implements Countable, JsonSerializable {
 public function count() {return 1;}
 public function jsonSerialize(){return [];}
 }
 `, "override-final:getCode", "abstract-method-missing:Missing")
}

func TestInheritanceAdaptationsAndConstructors(t *testing.T) {
	checkInheritance(t, `
 interface Handler {function handle(int $n);}
 trait T {protected function handle(int $n){}}
 class Worker implements Handler {use T{handle as public;}}
 abstract class Factory {abstract public function __construct(int $x); public function go(){new static(2);}}
 class Concrete extends Factory {function __construct(){}}
 class FinalFactory {final private function __construct(){}}
 class Invalid extends FinalFactory {public function __construct(){}}
 class Base {function defaulted(int $i=null){}}
 class Derived extends Base {function defaulted(?int $i){}}
 `, "override-incompatible:__construct", "override-final:__construct", "override-incompatible:defaulted")
}

func TestInheritanceInvalidDeclarations(t *testing.T) {
	checkInheritance(t, `
 abstract class Bad {
  final abstract function sealed();
  abstract private function hidden();
  function missingBody();
  abstract public function body(){}
 }
 interface HasBody { public function invalid(){} }
 trait HasHook { abstract private function doIt(); }
 `, "abstract-method-invalid:sealed", "abstract-method-invalid:hidden", "abstract-method-invalid:missingBody", "abstract-method-invalid:body", "abstract-method-invalid:invalid")
}

func TestInheritancePrivateTraitAndIncompleteBase(t *testing.T) {
	checkInheritance(t, `
 trait Hook {abstract private function handle(int $id);}
 class UsesHook {use Hook; private function handle(int $id){}}
 class Different extends UsesHook {public function handle(string $s){}}
 class Local extends External {abstract public function run();}
 `, "abstract-method-missing:run")
}

func TestInheritanceCrossFileEdits(t *testing.T) {
	withPHP(t, `<?php namespace Contracts; interface Handler{function run(array $items):bool;}`,
		func(_ document.View, idx *index.Index, _ func(string) lsp.Position) {
			docs, err := document.NewManager(document.EncodingUTF16)
			if err != nil {
				t.Fatal(err)
			}
			defer docs.CloseAll()
			const uri = "file:///Worker.php"
			for i, tc := range []struct{ body, want string }{
				{"", "php-abstract-method-missing"},
				{"public function run(string $items):bool{return true;}", "php-override-incompatible"},
				{"public function run(iterable $items):bool{return true;}", ""},
			} {
				docs.Open(uri, i+1, `<?php namespace App; use Contracts\Handler as Job; class Worker implements Job {`+tc.body+"}")
				docs.WithDocument(uri, func(v document.View) {
					idx.UpdateDocument(v)
					got := SemanticDiagnostics(v, idx, config.PHP81)
					if tc.want == "" && len(got) != 0 || tc.want != "" && (len(got) != 1 || got[0].Code != tc.want || !strings.Contains(got[0].Message, `Contracts\Handler::run`)) {
						t.Errorf("version %d: %+v", i+1, got)
					}
				})
				docs.Close(uri)
			}
		})
}
