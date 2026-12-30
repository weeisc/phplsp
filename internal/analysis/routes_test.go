package analysis

import (
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestRouteActions(t *testing.T) {
	withPHP(t, `<?php
namespace App\Http\Controllers\Api;
class BaseController { public function inherited(){} }
class Orders extends BaseController {
 public function syncPackage($request){}
 public function __invoke(){}
 protected function hidden(){}
}
namespace Routes;
use App\Http\Controllers\Api\Orders as Alias;
use Illuminate\Support\Facades\Route as R;
$router->post('/sync', [\App\Http\Controllers\Api\Orders::class, 'syncPackage']);
R::prefix('v1')->get('/show', [Alias::class, "inherited"]);
R::match(['GET','POST'], '/a', ['uses' => 'App\Http\Controllers\Api\Orders@syncPackage']);
R::namespace('Api')->group(function(){
 $router->any('/b', 'Orders@syncPackage');
});
R::controller(Alias::class)->middleware('api')->group(function(){
 R::get('/list', 'syncPackage');
 R::get('/blank', '');
});
R::group(['controller'=>Alias::class], function(){ R::post('/go', "syncPackage"); });
R::post('/single', Alias::class);
R::post('/concat', Alias::class . '@syncPackage');
R::post('/uses', ['uses'=>[Alias::class, 'syncPackage']]);
R::get('/legacy', 'App\\Http\\Controllers\\Api\\Orders@syncPackage');
R::get('/string', ['App\\Http\\Controllers\\Api\\Orders','syncPackage']);
R::get('/empty', [Alias::class,'']);
R::get('/partial', [Alias::class,'sy']);
R::get('/path', [Alias::class, 'hidden']);
R::get('/missing', [Alias::class, 'missing']);
R::get('/dynamic', [Alias::class, "sync$var"]);
$client->post('/example', [Alias::class, 'syncPackage']);
$data = [Alias::class, 'syncPackage'];
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tc := range [][2]string{
			{"Orders::class, 'syn", "syncPackage"},
			{"Alias::class, \"inh", "inherited"},
			{"Api\\Orders@syn", "syncPackage"},
			{"'/b', 'Orders@syn", "syncPackage"},
			{"'/list', 'syn", "syncPackage"},
			{"'/go', \"syn", "syncPackage"},
			{"'/single', Alias::cla", "__invoke"},
			{"Alias::class . '@syn", "syncPackage"},
			{"'uses'=>[Alias::class, 'syn", "syncPackage"},
			{"Api\\\\Orders@syn", "syncPackage"},
			{"Orders','syn", "syncPackage"},
		} {
			p := pos(tc[0])
			d := Definition(v, idx, p)
			h := Hover(v, idx, p)
			if len(d) != 1 || d[0].Range.Start.Line != pos("function "+tc[1]).Line || h == nil || !strings.Contains(h.Contents.Value, tc[1]) {
				t.Errorf("wrong route %s: %+v", tc[0], d)
			}
		}
		for _, marker := range []string{"'/blank', '", "'/partial', [Alias::class,'sy", "Orders::class, 'syn", "'/b', 'Orders@sy"} {
			list := Completion(v, idx, config.PHP81, pos(marker))
			if !hasCompletion(list, "syncPackage") || hasCompletion(list, "hidden") {
				t.Errorf("route completion %s", marker)
			}
			for _, it := range list.Items {
				if it.Label == "syncPackage" && strings.Contains(it.InsertText, "(") {
					t.Errorf("call syntax in action %s", it.InsertText)
				}
			}
		}
		for _, marker := range []string{"'/empty', [Alias::class,'", "'hidden", "'missing", "\"sync$", "'/example', [Alias::class, 'syn", "$data = [Alias::class, 'syn"} {
			if d := Definition(v, idx, pos(marker)); len(d) != 0 {
				t.Errorf("%s should not resolve: %+v", marker, d)
			}
		}
	})
}
