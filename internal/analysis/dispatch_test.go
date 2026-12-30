package analysis

import (
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestInterproceduralArguments(t *testing.T) {
	checkInferredMembers(t, `<?php
class Client { function send(){} }
class Job {
 function run(Client $client) {
    $this->step(value: $client, id: 1);
    $callback = static function ($arg) { $arg->send(); };
    $callback($client);
    $other->finish(42);
    $this->unsafe($client); $this->unsafe($unknown);
    $this->cycle($client);
 }
 /** @param object $value */
 protected function step($id, $value) { self::finish($value); }
 private static function finish(&$item){ $item->send(); }
 private function unsafe($bad){ $bad->send(); }
 private function cycle($x){ $this->cycle($x); $x->send(); }
}
`, [][2]string{{"$item->", "send"}, {"$arg->", "send"}}, "$bad->se", "$x->se")
}

func TestDispatchFactories(t *testing.T) {
	withPHP(t, `<?php
class Base {public static function make(): static { return new static; }}
class A extends Base {function run(){} function clear(){}}
class B extends Base {function run(){}}
class Job {
 function choose($x) {switch($x) {case 1:return A::make(); case 2:return B::make(); default:throw new Exception;}}
 function pick($x) {return match($x){1=>new A,2=>new B,default=>throw new Exception};}
 function byName($x) {switch($x){case 1:return A::class;case 2:return B::class;default:return null;}}
 function bad($x){return match($x){1=>A::make(),default=>B::missing()};}
 function test($x){
   $job=$this->choose($x);
   $job->run();
   if ($job && method_exists($job,'clear')) { $job->clear(); }
   if (!method_exists($job,'clear')) { $job->clear(); }
   $this->pick($x)->run();
   $cls=$this->byName($x);
   $cls::make()->run();
   $raw=match($x){1=>A::class,2=>B::class,default=>null};
   $raw::make()->run();
   $this->bad($x)->run();
 }
}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, s := range []string{"$job->", "pick($x)->", "$cls::make()->", "$raw::make()->"} {
			p := pos(s)
			if got := Definition(v, idx, p); len(got) != 2 || Hover(v, idx, p) == nil || !hasCompletion(Completion(v, idx, config.PHP81, p), "run") {
				t.Errorf("%s: got %v", s, got)
			}
		}
		if len(Definition(v, idx, pos("&& method_exists($job,'clear')) { $job->"))) != 1 {
			t.Error("guarded method")
		}
		if Hover(v, idx, pos("!method_exists($job,'clear')) { $job->")) != nil || Hover(v, idx, pos("bad($x)->")) != nil || hasCompletion(Completion(v, idx, config.PHP81, pos("$job->")), "clear") {
			t.Error("unsafe dispatch")
		}
	})
}

func TestDispatchNarrowing(t *testing.T) {
	checkInferredMembers(t, `<?php
interface Driver {}
class Adapter implements Driver { function optional(){} }
class Other { function optional(){} }
class Group { /** @var array<string, Adapter[]> */ public array $members=[]; }
function run(Driver $d,Group $group){
 if(method_exists($d,'optional') && $d->optional()){}
 $d->optional();
 $items=$group->members['x'] ?? [];
 foreach($items as $item){ $item->optional(); }
 try { $result=new Adapter; } catch(Exception $e) {throw $e;}
 $result->optional();
}
`, [][2]string{{"&& $d->", "optional"}, {"$item->", "optional"}, {"$result->", "optional"}}, "{}\n $d->op")
}

func TestDispatchProvider(t *testing.T) {
	withPHP(t, `<?php
namespace Torann\GeoIP {class GeoIP{function getClientIP(){}}}
namespace App {class Tracer{function trace(){}}
function run(){ app('trace-key')->trace(); geoip()->getClientIP(); geoip('ip')->getClientIP(); }}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		mgr, err := document.NewManager(document.EncodingUTF16)
		if err != nil {
			t.Fatal(err)
		}
		defer mgr.CloseAll()
		const uri = "file:///bootstrap/app.php"
		mgr.Open(uri, 1, `<?php $app=new Illuminate\Foundation\Application(); $app->singleton('trace-key', App\Tracer::class);`)
		mgr.WithDocument(uri, idx.UpdateDocument)
		if len(Definition(v, idx, pos("app('trace-key')->"))) != 1 || len(Definition(v, idx, pos("geoip()->"))) != 1 || Hover(v, idx, pos("geoip('ip')->")) != nil {
			t.Error("binding or helper")
		}
		idx.RemoveFile(uri)
		if Hover(v, idx, pos("app('trace-key')->")) != nil {
			t.Error("stale binding")
		}
	})
}

func TestDispatchDynamicProxy(t *testing.T) {
	checkInferredMembers(t, `<?php
class Worker {function run(){}}
class Proxy {
 private $cache=[];
 private function get($id){
   if(isset($this->cache[$id]))return $this->cache[$id];
   $this->cache[$id]=new Worker;
   return $this->cache[$id];
 }
 function __call($name,$args){$obj=$this->get(1);$obj->{$name}(...$args);}
}
class Factory {
 private static $map=[1=>'\\Worker'];
 private $cache=[];
 function make($key){ $this->cache[$key]=new (self::$map[$key]); return $this->cache[$key]; }
}
class Bad {
 function __call($name,$args){$obj=$this->get(1);$obj->other(...$args);}
 function get(){return new Worker;}
}
$p=new Proxy; $p->run();
$f=new Factory; $f->make(1)->run();
$b=new Bad; $b->run();
`, [][2]string{{"$p->", "run"}, {"make(1)->", "run"}}, "$b->ru")
}

func TestInterproceduralCallback(t *testing.T) {
	checkInferredMembers(t, `<?php
namespace Illuminate\Database\Eloquent;
class Model {}
class Collection {function isEmpty(){}}
namespace App;
class Store extends \Illuminate\Database\Eloquent\Model {
 public static function batch($n,callable $fn) {
  $q=self::query()->where('id',1);
  $q->chunkById($n,function($rows)use($fn){$fn($rows);});
 }
}
class Job {
 function handle(){Store::batch(4,function($rows){$this->consume($rows);});}
 private function consume($batch){$batch->isEmpty();}
}
`, [][2]string{{"$batch->", "isEmpty"}})
}

func TestInterproceduralForwarding(t *testing.T) {
	withPHP(t, `<?php
class One {function error(){}}
class Two {function error(){}}
class Batch {
 public static function start(?callable $onError){return self::process(false,$onError);}
 private static function process($flag,?callable $onError){
  $client=$flag?new One:new Two;
  $client->onError(function($k)use($client,$onError){$onError($k,$client);});
 }
}
Batch::start(function($key,$obj){$obj->error(); $key->error();});
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		if len(Definition(v, idx, pos("$obj->"))) != 2 || Hover(v, idx, pos("$key->")) != nil {
			t.Error("callback argument forwarded through wrapper")
		}
	})
}

func TestInterproceduralExternal(t *testing.T) {
	withPHP(t, `<?php
namespace Illuminate\Database\Eloquent {class Model {}}
namespace App {
class User extends \Illuminate\Database\Eloquent\Model{ function save(){} }
class Work {
 public static function handle($row){$row->save();}
 public function start($model){$this->finish($model);}
 /** @param UndefinedHint $table */
 private function finish($table){$table::load();}
}
class Table {public static function load(){}}
class Config {public static $model=Table::class;}
}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		mgr, err := document.NewManager(document.EncodingUTF16)
		if err != nil {
			t.Fatal(err)
		}
		defer mgr.CloseAll()
		const uri = "file:///Caller.php"
		mgr.Open(uri, 1, `<?php namespace Client;
use App\Work as Job;
use Illuminate\Support\Facades\Cache;
function go(){
 $data=Cache::remember('key',5,function(){return \App\User::query()->where('id',1)->first();});
 if($data){ Job::handle($data); }
 (new Job)->start(\App\Config::$model);
}`)
		mgr.WithDocument(uri, idx.UpdateDocument)
		for _, marker := range []string{"$row->", "$table::"} {
			if len(Definition(v, idx, pos(marker))) != 1 {
				t.Errorf("cross-file %s", marker)
			}
		}
		mgr.Open("file:///Other.php", 1, `<?php \App\Work::handle($unknown);`)
		mgr.WithDocument("file:///Other.php", idx.UpdateDocument)
		if Hover(v, idx, pos("$row->")) != nil {
			t.Error("conflicting caller")
		}
		idx.RemoveFile(uri)
		if Hover(v, idx, pos("$table::")) != nil {
			t.Error("stale caller")
		}
	})
}

func TestDispatchDriverTable(t *testing.T) {
	withPHP(t, `<?php
class Foo{static function fetch(){}}
class Bar{static function fetch(){}}
class Registry{
 const DRIVERS=[1=>['item'=>Foo::class,'label'=>'Foo','mixed'=>Foo::class],2=>['item'=>Bar::class,'label'=>'Bar','mixed'=>42]];
 static function select($platform,$key):mixed{return self::lookup(self::DRIVERS,$platform,$key);}
 private static function lookup(array $map,$id,$key):mixed{
   $row=$map[$id]??null;
   if(!$row)throw new Exception();
   return $row[$key];
 }
}
class Task{
 function driver($id,$key){return Registry::select($id,$key);}
 function run($p,$unknown){
  $model=$this->driver($p,'item');$model::fetch();
  $label=$this->driver($p,'label');$label::fetch();
  $mixed=$this->driver($p,'mixed');$mixed::fetch();
  $unresolved=$this->driver($p,$unknown);$unresolved::fetch();
 }
}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		if len(Definition(v, idx, pos("$model::"))) != 2 {
			t.Error("class string column")
		}
		for _, s := range []string{"$label::", "$mixed::", "$unresolved::"} {
			if Hover(v, idx, pos(s)) != nil {
				t.Error("unsafe column", s)
			}
		}
	})
}

func TestInterproceduralReturnedCallback(t *testing.T) {
	checkInferredMembers(t, `<?php
namespace Illuminate\Database\Eloquent;
class Model {}
class Collection {function isEmpty(){}}
namespace App;
class Rows extends \Illuminate\Database\Eloquent\Model {
 public static function scan(callable $fn, array $options) {
  $filter=$options['filter']??null;
  $query=self::query();
  $query->chunk(100,function($batch) use($filter,$fn){
   if($filter){$batch=$filter($batch);}
   $fn($batch);
  });
 }
}
class Filters {
 public static function valid():callable{return function($list){$list->isEmpty();};}
 public static function other():callable{return function($unknown){$unknown->isEmpty();};}
}
Rows::scan(function($data){}, ['filter'=>Filters::valid(),'other'=>Filters::other()]);
`, [][2]string{{"$list->", "isEmpty"}}, "$unknown->isE")
}

func TestDispatchAmbiguousEvidence(t *testing.T) {
	withPHP(t, `<?php
 class A {function send(){}}
 class B {}
 class Job {
  static function go(){self::accept(new A);}
  static function accept($item){$item->send();}
  function test($flag){
   $worker=$flag?new A:new B;
   if(method_exists($worker,'send')){
     $worker=$flag?new B:new A;
     $worker->send();
   }
  }
 }
 Job::accept($external);
 `, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, s := range []string{"$item->", "$worker->"} {
			if Hover(v, idx, pos(s)) != nil {
				t.Errorf("ambiguous %s", s)
			}
		}
	})
}
