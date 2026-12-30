package analysis

import (
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func checkInferredMembers(t *testing.T, src string, checks [][2]string, negative ...string) {
	t.Helper()
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tc := range checks {
			p := pos(tc[0])
			if !hasCompletion(Completion(v, idx, config.PHP81, p), tc[1]) || Hover(v, idx, p) == nil {
				t.Error(tc)
			}
			if tc[1] != "getMessage" && len(Definition(v, idx, p)) != 1 {
				t.Errorf("missing definition %v", tc)
			}
		}
		for _, s := range negative {
			if Hover(v, idx, pos(s)) != nil {
				t.Errorf("type leaked: %s", s)
			}
		}
	})
}

func TestInferenceCallbacks(t *testing.T) {
	checkInferredMembers(t, `<?php
namespace Illuminate\Database\Eloquent;
class Model {public function getTable(){}}
class Builder {}
class Collection {public function groupBy($fn){} public function toArray(){}}
namespace Illuminate\Support;
class Collection {public function toArray(){}}
namespace Illuminate\Database;
class Connection {public function getPdo(){}}
namespace App;
class CustomBuilder extends \Illuminate\Database\Eloquent\Builder {
 function run(){ $this->getModel()->getTable(); $this->getConnection()->getPdo(); }
}
class Row extends \Illuminate\Database\Eloquent\Model {public function show(){}}
function run(){
 Row::query()->chunkById(100,function($batch){
   $batch->groupBy(function($r){$r->show();})->toArray();
 });
 Row::query()->get()->keyBy(fn($row)=>$row->show());
 Row::query()->chunk(2,function($items){$items->toArray();});
 $unknown->chunk(2,function($other){$other->toArray();});
 Row::query()->chunk(2,function($rows,$page){$page->toArray();});
}
`, [][2]string{{"$batch->", "groupBy"}, {"$r->", "show"}, {"$row->", "show"}, {"})->", "toArray"}, {"$items->", "toArray"}, {"->getModel()->", "getTable"}, {"->getConnection()->", "getPdo"}}, "$other->toA", "$page->toA")
}

func TestInferenceLaravelContracts(t *testing.T) {
	checkInferredMembers(t, `<?php
namespace Illuminate\Http;
class Request {public function header(){}}
namespace Illuminate\Contracts\Auth;
interface Factory {function guard();}
namespace Illuminate\Log;
class LogManager {public function info(){}}
namespace Illuminate\Contracts\Cache;
interface LockProvider {/** @return Lock */ function lock();}
interface Lock {function release();}
namespace App;
use Illuminate\Support\Facades\Cache;
class Worker implements \Illuminate\Contracts\Queue\ShouldQueue {
 function failed($exception){$exception->getMessage();}
}
class Custom extends \Illuminate\Auth\Middleware\Authenticate {
 function handle($request,$next){$request->header();}
}
class Other {
 function failed($e){$e->getMessage();}
 function handle($r){$r->header();}
}
function run(){
 app('request')->header();
 auth()->guard();
 logger()->info();
 Cache::store('redis')->lock('a')->release();
 logger('message')->info();
}
`, [][2]string{{"$exception->", "getMessage"}, {"$request->", "header"}, {"app('request')->", "header"}, {"auth()->", "guard"}, {"logger()->", "info"}, {"store('redis')->", "lock"}, {"->lock('a')->", "release"}}, "$e->getM", "$r->hea", "logger('message')->in")
}

func TestInferenceExpressionTypes(t *testing.T) {
	checkInferredMembers(t, `<?php
namespace App;
class Chain {
 function start(){ $this->ready=true; return $this; }
 function end(){}
}
class Factory {
 function create(){return new Chain();}
 function unknown($flag){ if($flag)return new \stdClass(); return new Chain(); }
 function bad(): string {return new Chain();}
}
function work(Factory $f,?Chain $chain,$input){
 $chain=$chain??new Chain();
 $chain->end();
 $f->create()->start()->end();
 $f->unknown(true)->end();
 $f->bad()->end();
 if($input instanceof Chain){ $input->start(); }else{$input->end();}
 $input instanceof Chain ? $input->end() : null;
 $input->end();
}
`, [][2]string{{"$chain->", "end"}, {"->create()->", "start"}, {"->start()->", "end"}, {"{ $input->", "start"}, {"? $input->", "end"}}, "->unknown(true)->en", "->bad()->en", "else{$input->en", "null;\n $input->en")
}

func TestInferenceBranchReceivers(t *testing.T) {
	withPHP(t, `<?php
namespace Endpoints;
class A {public function execute(): R {} public function onlyA(){} }
class B {public function execute(): S {}}
class C extends B{}
class R {public function result(){}}
class S {public function result(){}}
class Factory {
 function build($x){
   if ($x===1) {return new A();}
   if ($x===2) {return new B();}
   return new C();
 }
}
function run($x,Factory $factory){
 if($x===1){$sdk=new A();}elseif($x===2){$sdk=new B();}else{$sdk=new C();}
 $sdk->execute()->result();
 $alternative=$x?new A():new B();
 $alternative->execute();
 $selected=match($x){1=>new A(),2=>new B(),default=>new C()};
 $selected->execute();
 $factory->build($x)->execute();
 if($x){$one=new A();}
 $one->execute();
 if($x){$unknown=new A();}else{$unknown=unresolved();}
 $unknown->execute();
 $old=new A();
 if($x){$old=new B();}else{$old=unresolved();}
 $old->execute();
}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, prefix := range []string{"$sdk->", "$alternative->", "$selected->", "->build($x)->", "->execute()->"} {
			name := "execute"
			if prefix == "->execute()->" {
				name = "result"
			}
			p := pos(prefix)
			d := Definition(v, idx, p)
			list := Completion(v, idx, config.PHP81, p)
			if !hasCompletion(list, name) || hasCompletion(list, "onlyA") || len(d) != 2 || d[0].Range == d[1].Range || Hover(v, idx, p) == nil {
				t.Errorf("%s %+v", prefix, d)
			}
			if PrepareRename(v, idx, p, "") != nil {
				t.Error("ambiguous reference cannot be renamed")
			}
		}
		for _, m := range []string{"$unknown->ex", "$one->ex", "$old->ex"} {
			if Hover(v, idx, pos(m)) != nil {
				t.Error(m)
			}
		}
	})
}

func TestInferenceCoreTypes(t *testing.T) {
	withPHP(t, `<?php
class Failure extends \RuntimeException { function __construct(){parent::__construct();} }
$r=new ReflectionClass(Failure::class);
$r->getConstants();
$r->getProperty('key')->setAccessible(true);
foreach($r->getProperties() as $p){$p->getName();$p->getValue();}
(new ReflectionMethod('a','b'))->isStatic();
(new DateTimeImmutable())->setTimezone(new DateTimeZone('UTC'))->format('Y');
(new DateTime())->modify('-1 day')->setTime(0,0)->getTimestamp();
$q=new SplQueue(); $q->enqueue(1); $q->bottom();
(new SplFileInfo('name'))->getFileName();
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tc := range [][2]string{{"parent::", "__construct"}, {"$r->", "getConstants"}, {"->getProperty('key')->", "setAccessible"}, {"$p->", "getName"}, {"$p->getV", "getValue"}, {"'b'))->", "isStatic"}, {"'UTC'))->", "format"}, {"->setTime(0,0)->", "getTimestamp"}, {"$q->", "enqueue"}, {"$q->bo", "bottom"}, {"'name'))->", "getFilename"}} {
			p := pos(tc[0])
			if !hasCompletion(Completion(v, idx, config.PHP81, p), tc[1]) || Hover(v, idx, p) == nil || len(Definition(v, idx, p)) != 0 {
				t.Error(tc)
			}
		}
	})
}

func TestInferenceBuilderWrappers(t *testing.T) {
	checkInferredMembers(t, `<?php
namespace Illuminate\Pagination;
class LengthAwarePaginator {public function toArray(){}}
namespace Illuminate\Database\Query;
class Builder {public function sql(){}}
namespace Illuminate\Database\Eloquent;
class Builder {}
namespace App;
use Illuminate\Database\Eloquent\Builder;
class Entry extends \Illuminate\Database\Eloquent\Model {public function display(){}}
class Service {
 public static function apply(Builder $q,$fields):Builder {
  foreach($fields as $column=>$value){$q->where($column,$value);}
  return $q;
 }
 public static function replace(Builder $q):Builder {
  $q=Other::query();
  return $q;
 }
}
Service::apply(Entry::query(),[])->first()->display();
Service::replace(Entry::query())->first()->display();
Entry::query()->paginate(10)->toArray();
Entry::query()->getQuery()->sql();
`, [][2]string{{"[])->first()->", "display"}, {"paginate(10)->", "toArray"}, {"getQuery()->", "sql"}}, "replace(Entry::query())->first()->di")
}

func TestInferenceGuardedAssignments(t *testing.T) {
	checkInferredMembers(t, `<?php
class Client {function send() {}}
function work($key){
 try { $service=new Client(); }catch(Throwable $e){return;}
 $service->send();
 try { $maybe=new Client(); }catch(Throwable $e){logError($e);}
 $maybe->send();
 static $cached=[];
 if(empty($cached[$key])){$cached[$key]=new Client();}
 $client=$cached[$key];
 $client->send();
 $wrong=$cached[1];
 $wrong->send();
 static $instance;
 empty($instance) && $instance=new Client();
 $instance->send();
}
`, [][2]string{{"$service->", "send"}, {"$client->", "send"}, {"$instance->", "send"}}, "$maybe->se", "$wrong->se")
}

func TestInferenceTraitAndMacroReceivers(t *testing.T) {
	checkInferredMembers(t, `<?php
namespace App;
class ParentType { function inherited(){} }
trait Common {
 /** @return static */
 public static function make(){}
 function run(){self::make()->inherited(); $this->inherited();}
}
class Child extends ParentType {use Common;}
class Handler {public function submit(){}}
class Provider extends \Illuminate\Support\ServiceProvider {
 function boot(){
 Handler::macro('send',function(){ $this->submit(); });
 }
}
class Tools {function other(){ $this->submit(); }}
`, [][2]string{{"make()->", "inherited"}, {"$this->", "inherited"}, {"function(){ $this->", "submit"}}, "other(){ $this->sub")
}

func TestInferenceDerivedProperties(t *testing.T) {
	checkInferredMembers(t, `<?php
class Temp {function createDir(){}}
class Processor {/** @return Temp|null */ function temp(){}}
class Pipeline {
 private $processor,$temp,$mixed;
 function __construct(){
  $this->processor=new Processor();
  $this->temp=$this->processor->temp();
  $this->mixed=$this->processor->temp();
  $this->mixed=null;
 }
 function run(){ $this->temp->createDir(); $this->mixed->createDir(); }
}
`, [][2]string{{"$this->temp->", "createDir"}}, "$this->mixed->cre")
}
func TestInferenceLoopClassDispatch(t *testing.T) {
	checkInferredMembers(t, `<?php
namespace Illuminate\Database\Eloquent;
class Builder {function where($key){} function update($values){}}
class Model {public static function query(): Builder {}}
namespace App;
class A extends \Illuminate\Database\Eloquent\Model {function onlyA(){}}
class B extends \Illuminate\Database\Eloquent\Model {}
foreach([A::class,B::class] as $model){
 $q=$model::query()->where('x');
 $q->update([]);
 $q->first()->onlyA();
}
foreach([A::class,$input] as $unknown){$unknown::query();}
`, [][2]string{{"$model::", "query"}, {"$model::query()->", "where"}, {"$q->", "update"}}, "$q->first()->on", "$unknown::qu")
}
