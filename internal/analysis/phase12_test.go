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

func checkPhase12(t *testing.T, version config.PHPVersion, src string, want ...string) {
	t.Helper()
	withPHP(t, "<?php "+src, func(v document.View, _ *index.Index, _ func(string) lsp.Position) {
		cfg := config.Default()
		cfg.PHPVersion = version
		idx := index.New(cfg, v.Encoding)
		idx.UpdateDocument(v)
		var got []string
		for _, d := range append(VersionDiagnostics(v, version), FlowDiagnostics(v, idx)...) {
			if d.Code != "php-invalid-regex" && d.Code != "php-deprecated" {
				continue
			}
			start, end := v.Lines.OffsetFromPosition(d.Range.Start, v.Encoding), v.Lines.OffsetFromPosition(d.Range.End, v.Encoding)
			if d.Source != "phplsp" || d.Message == "" || d.Code == "php-invalid-regex" && d.Severity != lsp.SeverityError || d.Code == "php-deprecated" && d.Severity != lsp.SeverityWarning {
				t.Errorf("invalid diagnostic %+v", d)
			}
			got = append(got, strings.TrimPrefix(d.Code.(string), "php-")+":"+string(v.Src[start:end]))
		}
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("PHP %s: got %q, want %q", version, got, want)
		}
	})
}

func TestPhase12VersionThresholds(t *testing.T) {
	src := `function test($first=1, $second, string $opt=null){
  strftime('%Y'); utf8_encode('x'); get_class(); get_class($second);
  echo "${first}", "{$second}", '\${notInterpolated}';
  strlen(null); filter_var($first,FILTER_SANITIZE_STRING);
  fputcsv($first,[]); fputcsv($first,[],escape:'');
  trigger_error('oops', E_USER_ERROR);
 }`
	want := []string{"deprecated:$first"}
	checkPhase12(t, config.PHP80, src, want...)
	want = append(want, "deprecated:strftime", "deprecated:null", "deprecated:FILTER_SANITIZE_STRING")
	checkPhase12(t, config.PHP81, src, want...)
	want = append(want, "deprecated:utf8_encode", "deprecated:${first}")
	checkPhase12(t, config.PHP82, src, want...)
	want = append(want, "deprecated:get_class")
	checkPhase12(t, config.PHP83, src, want...)
	want = append(want, "deprecated:$opt", "deprecated:fputcsv", "deprecated:trigger_error")
	checkPhase12(t, config.PHP84, src, want...)
}

func TestPhase12ScopeAndSymbols(t *testing.T) {
	src := `
 namespace Other {function strftime($fmt){} }
 namespace App {
 use function Other\strftime;
 use function \utf8_decode as legacy;
 use Deprecated as Old;
 function preg_match($pattern,$s){}
 /** @deprecated use now */ function older(){}
 class Service {
  #[Old] public static function obsolete(){}
  /** @deprecated */ public function oldMethod(){}
  /** @deprecated */ public $oldProp;
  function strftime(){}
 }
 function go(Service $s){
  strftime('%Y'); \strftime('%m'); legacy('x'); $s->strftime(); older();
  Service::obsolete();$s->oldMethod();echo $s->oldProp;
  preg_match('/[/', ''); \preg_match('/[/', '');
 }
 }`
	want := []string{"deprecated:\\strftime", "deprecated:legacy", "deprecated:older", "deprecated:oldMethod", "deprecated:oldProp", "invalid-regex:'/[/'"}
	checkPhase12(t, config.PHP82, src, want...)
	checkPhase12(t, config.PHP84, src, append(want, "deprecated:obsolete")...)
}

func TestPhase12DynamicProperties(t *testing.T) {
	src := `
 class Box {public $value; function __construct(){$this->extra=1;$this->extra=2;}}
 #[AllowDynamicProperties] class OpenBox {}
 class Child extends OpenBox {}
 class Model {function __set($k,$v){}}
 class Unknown extends VendorBase{}
 function f(Child $c,Model $m,Unknown $u){
  $m->x=1; $c->x=1; $u->x=1;
  $b=new Box; $b->value=1; $b->bad=2;
  $o=new stdClass(); $o->x=3;
 }`
	checkPhase12(t, config.PHP81, src)
	checkPhase12(t, config.PHP82, src, "deprecated:extra", "deprecated:bad")
}

func TestPhase12BuiltinBoundary(t *testing.T) {
	checkPhase12(t, config.PHP84, `declare(strict_types=1);
 function f(?string $a=null,mixed $b=null,int|null $n=null,...$rest){
  strlen(null); preg_match(...); utf8_encode(...); get_class(...$rest);
  str_getcsv('x', escape:''); str_getcsv(...$rest);
  echo "\${a}"; $x='foreach'; echo '${n}';
 }
 trait Tool {static function run(){} public static $field;}
 class Host {use Tool;}
 Tool::run(); echo Tool::$field; Host::run();
 `, "deprecated:run", "deprecated:$field")
}

func TestPhase12Patterns(t *testing.T) {
	checkPhase12(t, config.PHP81, `
 function f($x,$regex){
  preg_match('/(?<=a)(?<g>中+)\\k<g>/u',$x);
  preg_match('#(a)\\1#',$x); preg_match('{a{2,3}}i',$x);
  preg_match("/$x(/", $x); preg_match($regex,$x);
  preg_match('/'.preg_quote($x,'/').'(/',$x);
  preg_quote('/[/'); preg_last_error();
  preg_match(pattern: '/[a-/', subject: $x);
  preg_match_all('~(~',$x); preg_split('/a/g',$x); preg_grep('abc',[]);
  preg_replace(['/ok/', '/[z-a]/'],'',$x);
  preg_replace_callback_array(['/(/'=>fn()=>'', '/ok/'=>fn()=>''],$x);
  preg_filter('/abc', '', $x);
  preg_replace_callback('/'.'a{4,2}'.'/',fn()=>1,$x);
  preg_match('/(?|a(b)|c(d))/',$x);
 }`, "invalid-regex:'/[a-/'", "invalid-regex:'~(~'", "invalid-regex:'/a/g'", "invalid-regex:'abc'", "invalid-regex:'/[z-a]/'", "invalid-regex:'/(/'", "invalid-regex:'/abc'", "invalid-regex:'/'.'a{4,2}'.'/'")
}

func TestPhase12PatternModifiers(t *testing.T) {
	src := `preg_match('/a/n',''); preg_match('/a/ir',''); preg_match('/foo\\/bar/iu',''); preg_match('~(?<x>a)(?<x>b)~J','');`
	checkPhase12(t, config.PHP81, src, "invalid-regex:'/a/n'", "invalid-regex:'/a/ir'")
	checkPhase12(t, config.PHP82, src, "invalid-regex:'/a/ir'")
	checkPhase12(t, config.PHP84, src)
}

func TestPhase12Factory(t *testing.T) {
	checkPhase12(t, config.PHP84, `
 class Root {/** @return static */ public static function me():Root{return new static;}}
 class Task extends Root { public $flag; }
 function test(){ $job=Task::me(); $job->flag=true; $job->typo=1; }`, "deprecated:typo")
}

func TestPhase12LocalPattern(t *testing.T) {
	checkPhase12(t, config.PHP81, `
 function f($s){$pattern='/[/'; /* comment */ return preg_match($pattern,$s);}
 function g($s){$pattern='/[/'; $pattern=$s; return preg_match($pattern,$s);}
 function h($s){$pattern='/[/'; mutate($pattern); return preg_match($pattern,$s);}
 function k($s){$patterns=['/ok/', '~(~']; return preg_replace($patterns,'',$s);}
 `, "invalid-regex:'/[/'", "invalid-regex:'~(~'")
}

func TestPhase12Nullable(t *testing.T) {
	src := `function f(?string $x=null,mixed $y=null,string|null $z=null,string $v=null,$r){}`
	checkPhase12(t, config.PHP80, src)
	checkPhase12(t, config.PHP81, src, "deprecated:$x")
	checkPhase12(t, config.PHP82, src, "deprecated:$x")
	checkPhase12(t, config.PHP83, src, "deprecated:$x", "deprecated:$y", "deprecated:$z")
	checkPhase12(t, config.PHP84, src, "deprecated:$x", "deprecated:$y", "deprecated:$z", "deprecated:$v")
}

func TestPhase12PCREVersions(t *testing.T) {
	src := `preg_match('~(?<=a{1,3})b~','ab');preg_match('/(?=a\\K)/','ab');`
	checkPhase12(t, config.PHP81, src, "invalid-regex:'~(?<=a{1,3})b~'")
	checkPhase12(t, config.PHP84, src, "invalid-regex:'/(?=a\\\\K)/'")
}

func TestPhase12Extensions(t *testing.T) {
	src := `function f($s,$enc){
 ctype_digit(48); ctype_lower(text: 'x'); ctype_test(48); ctype_upper($s);
 mb_convert_encoding($s,'HTML-ENTITIES','UTF-8');
 mb_convert_encoding($s,to_encoding:'UTF-8',from_encoding:'base64');
 mb_convert_encoding('base64','UTF-8',$enc);
 }`
	checkPhase12(t, config.PHP80, src)
	checkPhase12(t, config.PHP81, src, "deprecated:ctype_digit")
	checkPhase12(t, config.PHP82, src, "deprecated:ctype_digit", "deprecated:mb_convert_encoding", "deprecated:mb_convert_encoding")
}

func TestPhase12RegexStrings(t *testing.T) {
	checkPhase12(t, config.PHP84, `
 preg_match("\x7e(a)\x7e",'');
 preg_match("\057foo\u{2f}",'');
 preg_match('/abc/'.'u','');
 preg_replace_callback_array([/* head */ '/[/' /* key */ => fn()=>''],'');
 preg_match('/(?<中文>.+)/u','');
 preg_match('/a++(?=b)/','');
 preg_match('//','');
 `, "invalid-regex:'/[/'")
}
