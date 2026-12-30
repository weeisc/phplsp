package analysis

import (
	"fmt"
	"slices"
	"testing"

	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func checkFlow(t *testing.T, src string, want ...string) {
	t.Helper()
	withPHP(t, src, func(v document.View, idx *index.Index, _ func(string) lsp.Position) {
		var got []string
		for _, d := range FlowDiagnostics(v, idx) {
			start := v.Lines.OffsetFromPosition(d.Range.Start, v.Encoding)
			end := v.Lines.OffsetFromPosition(d.Range.End, v.Encoding)
			got = append(got, d.Code.(string)+":"+src[start:end])
			if d.Source != "phplsp" || d.Severity != lsp.SeverityWarning && d.Severity != lsp.SeverityHint {
				t.Errorf("bad diagnostic: %+v", d)
			}
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}

func TestFlowVariables(t *testing.T) {
	checkFlow(t, `<?php
function run($items, ...$rest){
 $unused = 7;
 $ok = $_SERVER['REQUEST_METHOD'] ?? '';
 foreach($items as $id=>&$row){
   [$a,$b]=$row;
   $byId[$id]=[$a,$b,$ok,$rest];
 }
 $n??=1;
 global $g; static $counter=0;
 try{echo $counter++, $g;} catch(Exception $e){echo $e->getMessage();}
 if(isset($missing) && !empty($optional))echo $optional;
 echo $other??'';
 echo '中文🧪',$typo,$typo;
 echo $later; $later=1; echo $later;
 $out=[];preg_match('/a/','a',$m); $out[]=$m;
 return [$out,$byId,$n];
}
`, "php-unused-variable:$unused", "php-undefined-variable:$typo", "php-undefined-variable:$later")
}

func TestFlowClosureScopes(t *testing.T) {
	checkFlow(t, `<?php
 function f($p){
  $local=1;
  $r=function($x)use(&$r,$local){return $x?$r($x-1):$local;};
  $nested=fn($v)=>fn()=>$p+$v+$local;
  $cb=function()use($p){echo $p,$local;};
  $keep=1; return [$r,$nested,$cb,compact('keep')];
 }
 function g(){ echo $local; }
`, "php-undefined-variable:$local", "php-undefined-variable:$local")
}

func TestFlowReplacementCounts(t *testing.T) {
	checkFlow(t, `<?php
namespace Example;
function preg_replace($p,$r,$s,$limit,$input) {}
function run(string $s) {
 \preg_replace('/x/', '', $s, /* limit */ 1, $count);
 \preg_replace('/x/', '', $s, count: $named);
 echo $count, $named;
 preg_replace('/x/', '', $s, 1, $unbound);
 \preg_replace('/x/', '', $s, $badLimit);
}
`, "php-undefined-variable:$unbound", "php-undefined-variable:$badLimit")
}

func TestFlowGuardedReceiver(t *testing.T) {
	checkFlow(t, `<?php
function readRow() {
 if (!empty($row->id)) return $row->id;
 if (isset($other->fields['id'])) echo $other->fields['id'], $missing;
 if (empty($absent->id)) echo $absent->id;
 if (isset($outside->id)) echo $outside->id;
 echo $outside->id;
}
`, "php-undefined-variable:$missing", "php-undefined-variable:$absent", "php-undefined-variable:$outside")
}

func TestFlowLifecycleWrites(t *testing.T) {
	checkFlow(t, `<?php
class Exporter {
 function __construct() { $this->prepare(); }
 protected function prepare() { $this->failed = []; }
 function rows() { $this->data = []; return $this->failed; }
 function events() { return function() { echo $this->data, $this->typo; }; }
 function unrelated() { echo $this->data; }
}
`, "php-deprecated:failed", "php-deprecated:data", "php-undefined-property:typo", "php-undefined-property:data")
}

func TestFlowContextWrites(t *testing.T) {
	withPHP(t, `<?php
class Context {}
class Other {}
class BaseProcessor { protected ?Context $ctx = null; }
function readContext(Context $c, Other $other) {
 echo $c->packages, $c->missing, $other->packages;
}
`, func(v document.View, idx *index.Index, _ func(string) lsp.Position) {
		const uri = "file:///Processor.php"
		mgr, err := document.NewManager(document.EncodingUTF16)
		if err != nil {
			t.Fatal(err)
		}
		defer mgr.CloseAll()
		mgr.Open(uri, 1, `<?php
class Processor extends BaseProcessor {
 function load() { $this->ctx->packages = []; /* $this->ctx->missing = []; */ }
}`)
		mgr.WithDocument(uri, idx.UpdateDocument)
		ds := FlowDiagnostics(v, idx)
		if len(ds) != 2 || ds[0].Message != "Undefined property Context::$missing" || ds[1].Message != "Undefined property Other::$packages" {
			t.Errorf("with writer: %v", ds)
		}
		idx.RemoveFile(uri)
		if ds = FlowDiagnostics(v, idx); len(ds) != 3 {
			t.Errorf("after removal: %v", ds)
		}
	})
}

func TestFlowUnreachable(t *testing.T) {
	checkFlow(t, `<?php
function f($v){
 if($v){return 1;}elseif(!$v){exit(1);}else{throw new Exception;}
 echo 'dead';
 echo 'more';
}
function g($xs){
 foreach($xs as $v){if($v)continue;echo $v;break;echo 2;}
 switch(count($xs)){case 1:return 1; echo 3;default:break;}
 if($xs)return 2; echo 4;
 goto finish;
 finish: return 5;
}
`, "php-unreachable:echo 'dead';", "php-unreachable:echo 2;", "php-unreachable:echo 3;")
}

func TestFlowMembers(t *testing.T) {
	checkFlow(t, `<?php
trait Common {function inherited(){}}
class Base {use Common; static $field; public $name; }
class Child extends Base {
 function run(){ $this->inherited(); echo self::$field, $this->name, $this->typo; $this->oops(); }
}
function f(?Child $x, $unknown){
 $x?->wrong();echo $x?->naem; Child::bad();echo Child::$missing;
 $other=new Child;$other->broken();
 $unknown->anything();$x->{'method'}();$x->{$unknown}();
 if(method_exists($x,'optional')){$x->optional();}
 if(property_exists($x,'custom'))echo $x->custom;
}
`, "php-undefined-method:oops", "php-undefined-method:wrong", "php-undefined-method:bad", "php-undefined-method:broken", "php-undefined-property:typo", "php-undefined-property:naem", "php-undefined-property:$missing")
}

func TestFlowDynamic(t *testing.T) {
	checkFlow(t, `<?php
namespace Illuminate\Database\Eloquent {class Model {} class Builder {}}
namespace Illuminate\Support\Facades {class Facade {}}
namespace App {
 class Order extends \Illuminate\Database\Eloquent\Model {}
 class Tasks extends \Illuminate\Support\Facades\Facade {}
 class Proxy {function __get($k){} function __call($m,$a){} public static function __callStatic($m,$a){}}
 class Unknown extends External {}
 trait UsesHost {function test(){ $this->hostMethod(); }}
 /** @mixin Service */
 class Decorator {}
 function run(Order $o,Proxy $p,Unknown $u,Decorator $d){
   Order::whereStatus(1)->first();echo $o->total,$o->items; $o->loadMissing('items');
   Tasks::dispatchNow();$p->run();echo $p->id;Proxy::run();$u->foo();$d->viaMixin();
 }
}
`)
}

func TestFlowOutputAndLoops(t *testing.T) {
	checkFlow(t, `<?php
 class Tasks{public static function cancel($id,?array &$failures=null){}}
 function take(&$rows){}
 function sync($cmd,$curl,$sock){
  for($i=0;$i<32;$i+=$step){ $step=3; }
  curl_multi_exec($curl,$running);
  proc_open($cmd,[],$pipes);
  stream_socket_server($sock,$errno,$message);
  Tasks::cancel(1,failures:$failures);
  take($rows);
  echo $running,$pipes,$errno,$message,$failures,$rows;
  if(!empty($ids)){echo $ids;}
  if(isset($id) && $id>1)echo $id;
  if(isset($x)||$y)echo $x;
  echo $ids;
 }
`, "php-undefined-variable:$x", "php-undefined-variable:$y", "php-undefined-variable:$ids")
}

func TestFlowDynamicRealCases(t *testing.T) {
	checkFlow(t, `<?php
 trait Execute{function execute(){}}
 interface Sheets {function sheets();}
 class Task{
  use Execute{execute as private runAlias;}
  function __construct(){$this->options=[];}
  function run(){
    $this->runAlias();
    echo $this->options;
    if($this instanceof Sheets){$this->sheets();}
    $this->sheets();
  }
 }
 function go(\PDO $db, \ReflectionMethod $method){
  $db->exec("test"); $method->invoke(null);
  $tmp=new Task;
  $tmp->dynamic=1;
  echo $tmp->dynamic;
  echo $tmp->missing;
 }
`, "php-deprecated:options", "php-deprecated:dynamic", "php-undefined-method:sheets", "php-undefined-property:missing")
}

func TestFlowIndexAndSyntax(t *testing.T) {
	withPHP(t, `<?php class C{function f(){ $this->nope(); echo $bad; }}`, func(v document.View, idx *index.Index, _ func(string) lsp.Position) {
		if d := FlowDiagnostics(v, nil); len(d) != 1 || d[0].Code != "php-undefined-variable" {
			t.Errorf("early %v", d)
		}
		if d := FlowDiagnostics(v, idx); len(d) != 2 {
			t.Errorf("ready %v", d)
		}
	})
	checkFlow(t, `<?php function broken(){ $x=;echo $v; }`)
}

func TestFlowFrameworkEdges(t *testing.T) {
	checkFlow(t, `<?php
namespace {
 class DateTime {}
 function native(\DateTime $d){$d->format('c');}
}
namespace App {
 use Mockery;
 class Service {
   function run(){
     if(isset($this->map[1]))return $this->map[1];
     if(empty($this->cache[2])==false)return $this->cache[2];
     static::impl();
   }
 }
 class Child extends Service {public static function impl(){}}
 class Test {
   function make(): Service { return new class extends Service {public $history;}; }
   function check(Service $mock){
     $mock->shouldReceive('run')->with(Mockery::capture($sent));
     echo $sent;
     $obj=$this->make();echo $obj->history;
     $obj->mistake();
     $cmd=new Service();$cmd->typo();
   }
 }
 function format(){echo empty($data['foo'])?0:$data['foo'];}
}
`, "php-undefined-method:mistake", "php-undefined-method:typo")
}

func TestFlowGlobalAndGuards(t *testing.T) {
	checkFlow(t, `<?php $local=1; echo $missing;
 function run($a){if(!isset($a))return; if(empty($name))return;echo $name;}
`, "php-unused-variable:$local", "php-undefined-variable:$missing")
}

func TestFlowHintLimitFollowsSourceOrder(t *testing.T) {
	src := "<?php function run(){\n"
	for i := 0; i < 120; i++ {
		src += fmt.Sprintf("$unused%d=1;\n", i)
	}
	withPHP(t, src+"}", func(v document.View, idx *index.Index, _ func(string) lsp.Position) {
		got := FlowDiagnostics(v, idx)
		if len(got) != 100 {
			t.Fatalf("expected 100 hints, got %d", len(got))
		}
		if got[99].Range.Start.Line != 100 {
			t.Fatalf("expected the first 100 hints in source order, got %d hints ending at %v", len(got), got[len(got)-1].Range.Start)
		}
	})
}
