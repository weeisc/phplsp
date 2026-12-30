package analysis

import (
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestPhase22Forwarding(t *testing.T) {
	checkPhase18(t, `
function leaf($value,&$out){$out=$value;}
function middle(&$dest,$v){leaf(out:$dest,value:$v);}
function outer($x,&$result){return middle($result,$x);}
function maybe(&$target,$test){if($test){outer(new B,$target);}}
function copyOnly($value){$value=new B;}
function noop(&$obj){copyOnly($obj);}
function recursive(&$ref){recursive($ref);}
class Pipeline {
 function load(&$out){$out=new B;}
 function relay(&$value){$this->load($value);}
 static function raw(&$out){$out=new One;}
 static function viaStatic(&$obj){self::raw($obj);}
}
function proxy(Pipeline $p,&$value){$p->relay($value);}
function override(&$x){outer(new B,$x);$x=new One;}
function useIt(Pipeline $p,$flag){
 outer(new B,$obj);
 $obj->right();
 $first=new One;
 maybe($first,$flag);
 $first->both();
 $same=new One;noop($same);
 $same->left();
 proxy($p,$loaded);
 $loaded->right();
 Pipeline::viaStatic($staticResult);
 $staticResult->left();
 override($replaced);
 $replaced->left();
 recursive($unknown);
 $unknown->right();
}
`, map[string]string{"$obj->": "right", "$loaded->": "right", "$staticResult->": "left", "$first->": "both", "$same->": "left", "$replaced->": "left"}, map[string]string{"$same->": "right", "$first->": "left", "$unknown->": "right", "$replaced->": "right"})
}

func TestPhase22RuntimeOffsets(t *testing.T) {
	checkPhase18(t, `
function useKey($key,$foreign,$cond){
 $map=['one'=>new One,'two'=>new B];
 $map[$key]->left();
 if(isset($map[$key])){$map[$key]->both();}
 if(array_key_exists($key,$map)){$map[$key]->both();}
 if($key==='one'){$map[$key]->left();}
 if(in_array($key,['one','two'],true)){$map[$key]->both();}
 foreach($map as $name=>$obj){
   $map[$name]->both();
   $name=$foreign;
   $map[$name]->left();
 }
 $cache=[];
 $cache[$key]=new One;
 $cache[$key]->left();
 $cache[$foreign]->left();
 $cache[$key]=new B;
 $cache[$key]->right();
 $key=$foreign;
 $cache[$key]->right();
 $link=&$cache[$key];
 $link=new One;
 $cache[$key]->left();
 unset($cache[$key]);
 $cache[$key]->left();
}
`, map[string]string{"isset($map[$key])){$map[$key]->": "both", "$key,$map)){$map[$key]->": "both", "'one'){$map[$key]->": "left", "true)){$map[$key]->": "both", "$map[$name]->": "both", "$cache[$key]->": "left", "B;\n $cache[$key]->": "right", "$link=new One;\n $cache[$key]->": "left"}, map[string]string{"$map[$key]->": "left", "$map[$name]->": "right", "$cache[$foreign]->": "left", "$name=$foreign;\n   $map[$name]->": "left", "$key=$foreign;\n $cache[$key]->": "right", "unset($cache[$key]);\n $cache[$key]->": "left"})
}

func TestPhase22LoopAliases(t *testing.T) {
	checkPhase18(t, `
function rotate($flag,$skip,$list){
 $a=new One;$b=new B;
 $ref=&$a;
 while($flag){
   if($skip){$ref=&$b;continue;}
   $ref->both();
   break;
 }
 $ref->both();
 $ref=new B;
 $a->both();
 $b->right();
 $root=new One; $alias=&$root;
 do{$alias=new B;break;$alias=new One;}while($flag);
 $root->right();
 $before=new One; $tmp=&$before;
 for($i=0;$i<5;$i++){$tmp=new B;}
 $before->both();
 $origin=new One;$slot=&$origin;
 foreach($list as $item){if($skip)continue; $slot=new B; }
 $origin->both();
 $seed=new One; $ptr=&$seed;
 do{do{$ptr=new B;break 2;}while($flag);$ptr=new One;}while($flag);
 $seed->right();
 $safe=new One;$handle=&$safe;
 while($flag){unset($handle);$handle=new B;}
 $safe->left();
}
`, map[string]string{"$ref->": "both", "}\n $ref->": "both", "$a->": "both", "$b->": "right", "$root->": "right", "$before->": "both", "$origin->": "both", "$seed->": "right", "$safe->": "left"}, map[string]string{"$ref->": "left", "}\n $ref->": "left", "$a->": "left", "$before->": "left", "$origin->": "left", "$root->": "left", "$safe->": "right"})
}

func TestPhase22ForwardAcrossFiles(t *testing.T) {
	withPHP(t, phase18Types+`
function wrap(&$r){\Lib\write($r);}
function caller(){wrap($result);$result->right();}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		mgr, err := document.NewManager(document.EncodingUTF16)
		if err != nil {
			t.Fatal(err)
		}
		defer mgr.CloseAll()
		for i, typ := range []string{"B", "A"} {
			mgr.Open("file:///Writer.php", i+1, `<?php namespace Lib; function write(&$value){$value=new \Domain\`+typ+`;}`)
			mgr.WithDocument("file:///Writer.php", func(view document.View) { idx.UpdateDocument(view) })
			items := Completion(v, idx, config.PHP82, pos("$result->"))
			if hasCompletion(items, "right") != (i == 0) || hasCompletion(items, "left") != (i == 1) {
				t.Errorf("stale or missing forwarded type %s", typ)
			}
		}
	})
}

func TestPhase22ForeachReference(t *testing.T) {
	checkPhase18(t, `
function mutateRows($flag){
 $items=['one'=>new One,'two'=>new One];
 foreach($items as $id=>&$it){ if($flag)continue; $it=new B; }
 unset($it);
 $it=new One;
 $items['one']->both();
 $list=[new One,new One];
 foreach($list as &$row){$row=new B;}
 unset($row);
 foreach($list as $result){$result->right();}
 $map=['a'=>new One,'b'=>new One];
 foreach($map as &$value){}
 $value=new B;
 $map['a']->left();
 $map['b']->right();
 $safe=['first'=>new One];
 foreach($safe as &$elem){unset($elem);$elem=new B;}
 $safe['first']->left();
 $changed=['one'=>new One,'two'=>new One];
 foreach($changed as &$next){$next=new B;break;}
 $changed['one']->right();
 $changed['two']->left();
}
`, map[string]string{"$items['one']->": "both", "$result->": "right", "$map['a']->": "left", "$map['b']->": "right", "$safe['first']->": "left", "$changed['one']->": "right", "$changed['two']->": "left"}, map[string]string{"$items['one']->": "left", "$result->": "left", "$map['b']->": "left", "$safe['first']->": "right", "$changed['two']->": "right"})
}

func TestPhase22GuardInvalidation(t *testing.T) {
	checkPhase18(t, `
function guard($key,$other,$flag){
 $data=['one'=>new One,'two'=>new B];
 if(isset($data[$key])){
  $key=$other;
  $data[$key]->both();
 }
 $a=[];
 $a[$key]=new One;
 if($flag){$a[$key]=new B;}
 $a[$key]->left();
 $a[$key]=new B;
 $a=[];
 $a[$key]->right();
}
`, nil, map[string]string{"$data[$key]->": "both", "$a[$key]->": "left", "$a=[];\n $a[$key]->": "right"})
}

func TestPhase22CrossEffects(t *testing.T) {
	checkPhase18(t, `
function fill22(&$v){$v=new B;}
function throughAlias(&$v){$link=&$v; fill22($link);}
function pass22(&$v){throughAlias($v);}
function combined($key,$list,$skip){
 $row=[];
 pass22($row[$key]);
 $row[$key]->right();
 $prior=new One;
 $temp=&$prior;
 foreach($list as &$temp){$temp=new B;}
 unset($temp);
 $prior->left();
 $before=new One;
 $p=&$before;
 do{
  switch($skip){
   case 1:pass22($p);break 2;
   default:$p=new B;continue 2;
  }
  $p=new One;
 }while($skip);
 $before->right();
 $generic=[new One];
 $generic[$key]=new B;
 $generic[$key]->right();
}
`, map[string]string{"$generic[$key]->": "right", "$row[$key]->": "right", "$prior->": "left", "$before->": "right"}, map[string]string{"$generic[$key]->": "left", "$prior->": "right", "$before->": "left"})
}

func TestPhase22CastInReference(t *testing.T) {
	withPHP(t, `<?php
function readCount($key,$input){
 $parts=[];
 $ref=&$parts[$key];
 $ref['count']=(int)$input['count'];
 echo $ref['count'];
}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		h := Hover(v, idx, pos("echo $ref['cou"))
		if h == nil || !strings.Contains(h.Contents.Value, "count: int") {
			t.Errorf("expected cast integer, got %+v", h)
		}
	})
}
