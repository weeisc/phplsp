package analysis

import (
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestPhase21Outputs(t *testing.T) {
	checkPhase18(t, `
function create(&$out) { $out=new B; }
function copyFrom($input,&$out) { $out=$input; }
function unchanged($out) { $out=new B; }
function maybe(&$out,$flag) { if ($flag) $out=new B; }
/** @param-out One $out */
function typed(&$out) {}
class Loader {
 public static function bind(&$obj) { $obj=new One; }
 public function populate(array &$row) { $row['owner']=new B; }
}
function run($flag,Loader $loader) {
 $obj=new One;
 create($obj);
 $obj->right();
 $value=new B;
 copyFrom(out:$value, input:new One);
 $value->left();
 $old=new One;
 unchanged($old);
 $old->left();
 $arg=new One;
 maybe($arg,$flag);
 $arg->both();
 typed($typed);
 $typed->left();
 Loader::bind($bound);
 $bound->left();
 $row=['prior'=>new One];
 $loader->populate($row);
 $row['owner']->right();
 $row['prior']->left();
 $root=new One;
 $alias=&$root;
 create($alias);
 $root->right();
 $data=['field'=>new One];
 create($data['field']);
 $data['field']->right();
}
`, map[string]string{"$obj->": "right", "$value->": "left", "$old->": "left", "$arg->": "both", "$typed->": "left", "$bound->": "left", "['owner']->": "right", "['prior']->": "left", "$root->": "right", "['field']->": "right"}, map[string]string{"$obj->": "left", "$old->": "right", "$arg->": "left", "$root->": "left", "['field']->": "left"})
}

func TestPhase21DynamicKeys(t *testing.T) {
	checkPhase18(t, `
class Keys { public const SECOND='second'; }
function dynamic($flag,$other,$unknown) {
 $row=['first'=>new One,'second'=>new B,'other'=>new Result];
 $key='first';
 $row[$key]->left();
 $key=Keys::SECOND;
 $row[$key]->right();
 $p=$flag?'first':'second';
 $row[$p]->both();
 $k='first';
 if($flag){ $k='second'; }
 $row[$k]->both();
 $m=match($other){1=>'first',default=>'second'};
 $row[$m]->both();
 $row[$unknown]->left();
 $invalid=$flag?'first':'missing';
 $row[$invalid]->left();
 $name='slot';
 $out=[];
 $out[$name]=new One;
 $out['slot']->left();
 $out[$name]->left();
 $out[$name]=new B;
 $out['slot']->right();
 $ref=&$out[$name];
 $ref->right();
 $key2='one';
 $custom=[$key2=>new One,'two'=>new B];
 $custom['one']->left();
 $changed='first';
 $changed=$unknown;
 $row[$changed]->left();
}
`, map[string]string{"$row[$key]->": "left", "SECOND;\n $row[$key]->": "right", "$row[$p]->": "both", "$row[$k]->": "both", "$row[$m]->": "both", "$out['slot']->": "left", "$out[$name]->": "left", "B;\n $out['slot']->": "right", "$ref->": "right", "$custom['one']->": "left"}, map[string]string{"$row[$p]->": "left", "$row[$k]->": "right", "$row[$unknown]->": "left", "$row[$invalid]->": "left", "$row[$changed]->": "left"})
}

func TestPhase21ReferenceBranches(t *testing.T) {
	checkPhase18(t, `
function bind($flag,$mode) {
 $first=new One; $second=new B;
 if($flag){$x=&$first;}else{$x=&$second;}
 $x->both();
 $x=new B;
 $first->both();
 $second->right();
 $a=new One; $b=new B;
 if($flag){if($mode){$s=&$a;}else{return;}}else{$s=&$b;}
 $s->both();
 $early=new One;
 if($mode){$t=&$early;}else{throw new \Exception();}
 $t->left();
 $one=new One;
 $two=new B;
 $target=&$one;
 if($flag){$target=&$two;}
 $target->both();
 $item=new One;
 $swap=&$item;
 if($flag){$swap=new B;}
 $item->both();
 $p=new One;$q=new B;
 switch($mode){case 1:$branch=&$p;break;default:$branch=&$q;}
 $branch->both();
}
`, map[string]string{"$x->": "both", "$first->": "both", "$second->": "right", "$s->": "both", "$t->": "left", "$target->": "both", "$item->": "both", "$branch->": "both"}, map[string]string{"$x->": "left", "$first->": "left", "$second->": "left", "$s->": "right", "$target->": "left", "$item->": "left", "$branch->": "left"})
}

func TestPhase21OutputHover(t *testing.T) {
	withPHP(t, phase18Types+`
/** @phpstan-param-out array{user:One,count:int} $data */
function fill(array &$data) {}
function add(array &$log) { $log[]='created'; }
function sample() {
 $data=[];fill($data);
 $user=$data['user'];
 $log=[];add($log);
 foreach($log as $line){echo $line;}
}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for marker, want := range map[string]string{"$user=$da": "array{user:Domain\\A,count:int}", "echo $lin": "string"} {
			if h := Hover(v, idx, pos(marker)); h == nil || !strings.Contains(h.Contents.Value, want) {
				t.Errorf("%s want %s, got %+v", marker, want, h)
			}
		}
	})
}

func TestPhase21ConditionalWrites(t *testing.T) {
	checkPhase18(t, `
function replaceRef(&$dest){ $dest=new B; }
function alter(&$dest,$flag){ if($flag){$dest=new B;}else{$dest=new One;} }
function selection($flag,One $prior,$unknown) {
 $arg=new One;
 if($flag){replaceRef($arg);}
 $arg->both();
 alter($uninit,$flag);
 $uninit->both();
 $second=new B;
 if($flag){$ptr=&$prior;}else{$ptr=&$second;}
 $ptr=new B;
 $prior->both();
 $rows=['a'=>new One,'b'=>new One,'c'=>new One];
 $key=$flag?'a':'b';
 $rows[$key]=new B;
 $rows['a']->both();
 $rows['c']->left();
 $rows[$unknown]=new B;
 $rows['c']->both();
 $k='a';
 replaceRef($k);
 $before=['a'=>new One];
 $before[$k]->left();
}
`, map[string]string{"$arg->": "both", "$uninit->": "both", "$prior->": "both", "$rows['a']->": "both", "$rows['c']->": "left"}, map[string]string{"$arg->": "left", "$uninit->": "right", "$prior->": "left", "$rows['a']->": "left", "$before[$k]->": "left", "$unknown]=new B;\n $rows['c']->": "left"})
}

func TestPhase21CrossFileUpdate(t *testing.T) {
	withPHP(t, phase18Types+`
function readFileData(\Library\Loader $loader) {
 $item=new One;
 $ok=$loader->fetch($item);
 $item->right();
}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		mgr, err := document.NewManager(document.EncodingUTF16)
		if err != nil {
			t.Fatal(err)
		}
		defer mgr.CloseAll()
		const uri = "file:///Library.php"
		for version, body := range []string{`$out=new AliasB;`, `$out=new \Domain\A;`, `$out=unknownValue();`} {
			mgr.Open(uri, version+1, `<?php namespace Library; use Domain\B as AliasB; class Loader {public function fetch(&$out){`+body+` return true;}}`)
			mgr.WithDocument(uri, func(lib document.View) { idx.UpdateDocument(lib) })
			items := Completion(v, idx, config.PHP82, pos("$item->"))
			if hasCompletion(items, "right") != (version == 0) || hasCompletion(items, "left") != (version == 1) {
				t.Errorf("stale output for %s", body)
			}
		}
		idx.RemoveFile(uri)
		if idx.MayWriteOutput("fetch") {
			t.Error("deleted method is still a candidate")
		}
	})
}

func TestPhase21Rebinding(t *testing.T) {
	checkPhase18(t, `
function redirect($flag,$mode){
 $a=new One;$b=new B;
 try{$v=&$a;}catch(\Exception $e){$v=&$b;}
 $v->both();
 if($flag){$x=&$a;}elseif($mode){$x=&$b;}else{return;}
 $x->both();
 unset($x);
 $x=new B;
 $a->left();
 $k='first';
 $row=['first'=>new One,'second'=>new B];
 if($flag){$tmp=&$row[$k];}else{$tmp=&$row['second'];}
 $tmp->both();
}
`, map[string]string{"$v->": "both", "$x->": "both", "$a->": "left", "$tmp->": "both"}, map[string]string{"$v->": "left", "$x->": "right", "$a->": "right", "$tmp->": "left"})
}
