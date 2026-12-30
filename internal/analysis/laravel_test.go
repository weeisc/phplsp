package analysis

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestLaravel(t *testing.T) {
	src := `<?php
namespace App;
use Illuminate\Database\Eloquent\Model as Base;
use Illuminate\Support\Facades\Facade;
class Profile { public string $city; }
class Post extends Base { public string $title; }
/** @property-read Profile $info */
class User extends Base {
 protected $fillable = ['email','enabled'];
 protected $casts = ['enabled'=>'boolean', 'profile'=>Profile::class];
 protected function casts(): array {return ['joined'=>'datetime'];}
 public function getAddressAttribute(): Profile {return new Profile();}
 public function owner() { return $this->belongsTo(Profile::class); }
 public function posts() { return $this->hasMany(Post::class)->where('ok',1); }
}
interface Contract {}
class Service implements Contract { public function load(int $id): User {} private function secret() {} }
class Provider extends \Illuminate\Support\ServiceProvider {
 public function register(){ $this->app->singleton(Contract::class, Service::class); $this->app->bind('svc',Service::class); }
}
/** @method static Profile current() */
class Proxy extends Facade { protected static function getFacadeAccessor(){return 'svc';} }
class Controller {
 public function __construct(private Contract $repo) {}
 public function run(User $u, Contract $injected) {
   $u->enabled;
   $u->info->city;
   $u->profile->city;
   $u->address->city;
   $u->owner->city;
   $u->posts->first()->title;
   $u->posts()->get()->first()->title;
   User::query()->where('x',1)->firstOrFail()->email;
   User::find(1)->owner->city;
   Proxy::load(1)->email;
   Proxy::current()->city;
   app(Contract::class)->load(1);
   resolve(Service::class)->load(1);
   app()->make('svc')->load(1);
   $this->repo->load(1);
   $injected->load(1);
 }
}
`
	withPHP(t, src, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, pair := range [][2]string{
			{"$u->", "email enabled info address profile joined posts owner"},
			{"$u->info->", "city"}, {"$u->profile->", "city"}, {"$u->address->", "city"}, {"$u->owner->", "city"},
			{"$u->posts->first()->", "title"}, {"$u->posts()->get()->first()->", "title"},
			{"User::", "query find"}, {"->firstOrFail()->", "email"}, {"User::find(1)->owner->", "city"},
			{"Proxy::", "load current"}, {"Proxy::load(1)->", "email"}, {"Proxy::current()->", "city"},
			{"app(Contract::class)->", "load"}, {"resolve(Service::class)->", "load"}, {"app()->make('svc')->", "load"}, {"$this->repo->", "load"}, {"$injected->", "load"},
		} {
			list := Completion(v, idx, config.PHP83, pos(pair[0]))
			for _, name := range strings.Fields(pair[1]) {
				if !hasCompletion(list, name) {
					t.Errorf("%s missing %s", pair[0], name)
				}
			}
			if hasCompletion(list, "secret") {
				t.Error("private method leaked")
			}
		}
		for _, marker := range []string{"$u->ena", "$u->ow", "Proxy::lo", "$injected->lo", "->first()->tit"} {
			if len(Definition(v, idx, pos(marker))) != 1 || Hover(v, idx, pos(marker)) == nil {
				t.Errorf("no definition or hover: %s", marker)
			}
		}
		if h := Hover(v, idx, pos("$u->ena")); h == nil || !strings.Contains(h.Contents.Value, "bool") {
			t.Error("missing cast type")
		}
		if PrepareRename(v, idx, pos("$u->ena"), "") != nil {
			t.Error("virtual property rename")
		}
	})
}

func TestLaravelCollectionAndContainer(t *testing.T) {
	withPHP(t, `<?php
namespace Demo;
use Illuminate\Support\ServiceProvider;
use Illuminate\Database\Eloquent\Casts\Attribute;
interface Port {}
class Client implements Port {public function send(){}}
class Provider extends ServiceProvider {
 public $bindings=[Port::class=>Client::class];
 function register(){ $this->app->bind('client',fn()=>new Client()); }
}
class Record extends \Illuminate\Database\Eloquent\Model {
 public string $label;
 protected function billingClient(): Attribute {return Attribute::make(get: fn(): Client => new Client());}
}
class Gateway extends \Illuminate\Support\Facades\Facade {
 protected static function getFacadeAccessor(){return Client::class;}
}
function test(Record $r) {
 $r->billing_client->send();
 $rows=Record::where('active',1)->get();
 $rows[0]->label;
 foreach($rows as $row){$row->label;}
 app(Port::class)->send();
 app('client')->send();
 Gateway::send();
}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, marker := range []string{"billing_client->se", "$rows[0]->la", "$row->la", "app(Port::class)->se", "app('client')->se", "Gateway::se"} {
			if Hover(v, idx, pos(marker)) == nil {
				t.Errorf("no result at %s", marker)
			}
		}
	})
}

func TestLaravelGuardrails(t *testing.T) {
	withPHP(t, `<?php
class Plain {protected $fillable=['fake']; public function posts(){return $this->hasMany(Plain::class);} public function hello(){} }
class Other {public function correct(){}}
function app($name):Other{return new Other();}
function check(Plain $p){$p->fake;app(Plain::class)->correct();}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		if idx.FindProperty("Plain", "fake") != nil || idx.FindProperty("Plain", "posts") != nil || idx.LaravelResult("Plain", "find") != "" {
			t.Fatal("ordinary class treated as model")
		}
		if Hover(v, idx, pos("app(Plain::class)->cor")) == nil {
			t.Fatal("custom helper shadowed")
		}
	})
}

func TestLaravelCrossFileBindings(t *testing.T) {
	cfg := config.Default()
	cfg.RootPath = t.TempDir()
	cache := t.TempDir()
	write := func(file, src string) string {
		path := filepath.Join(cfg.RootPath, file+".php")
		if err := os.WriteFile(path, []byte("<?php namespace Demo; "+src), 0600); err != nil {
			t.Fatal(err)
		}
		return config.PathToURI(path)
	}
	write("Impl", `interface Port {} class Impl implements Port { public function work(): string {} } class Other implements Port {}`)
	write("Proxy", `class Proxy extends \Illuminate\Support\Facades\Facade {protected static function getFacadeAccessor(){return Port::class;}}`)
	write("Model", `class Model extends \Illuminate\Database\Eloquent\Model {protected $casts=['active'=>'bool']; public function users(){return $this->hasMany(Impl::class);}}`)
	uri := write("Provider", `class Provider extends \Illuminate\Support\ServiceProvider {function register(){ $this->app->bind(Port::class,Impl::class); }}`)
	for _, hits := range []int{0, 4} {
		idx := index.New(cfg, document.EncodingUTF16)
		stats := idx.IndexWorkspaceContext(context.Background(), cache)
		if stats.Hits != hits || idx.FindMethod("Demo\\Proxy", "work") == nil || idx.FindProperty("Demo\\Model", "active") == nil || idx.LaravelResult("Demo\\Model", "users") == "" {
			t.Fatalf("cache %+v", stats)
		}
		idx.RemoveFile(uri)
		if idx.FindMethod("Demo\\Proxy", "work") != nil {
			t.Fatal("stale binding")
		}
		idx.ReloadFile(uri)
		if idx.FindMethod("Demo\\Proxy", "work") == nil {
			t.Fatal("missing restored binding")
		}
	}
	extra := write("Second", `class Second extends \Illuminate\Support\ServiceProvider {function register(){ $this->app->bind(Port::class,Other::class); }}`)
	idx := index.New(cfg, document.EncodingUTF16)
	idx.IndexWorkspace()
	if idx.BoundType("Demo\\Port") != "Demo\\Port" {
		t.Fatal("ambiguous binding")
	}
	idx.RemoveFile(extra)
	if idx.BoundType("Demo\\Port") != "Demo\\Impl" {
		t.Fatal("binding not restored")
	}
}

func TestLaravelNoFalseBindings(t *testing.T) {
	withPHP(t, `<?php
class Base {}
class Unrelated extends Base {public $bindings=[X::class=>Fake::class];}
class Caster {public function get():Money {}}
class Invoice extends \Illuminate\Database\Eloquent\Model {protected $casts=['money'=>Caster::class];}
class Money {public function amount(){}}
function output(Invoice $i){$i->money->amount();}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		if idx.BoundType("X") != "X" {
			t.Error("binding from non-provider")
		}
		if Hover(v, idx, pos("money->amo")) == nil {
			t.Error("cast getter ignored")
		}
	})
}

func TestLaravelVendorAndInheritedRelations(t *testing.T) {
	withPHP(t, `<?php
namespace Illuminate\Database\Eloquent;
class Builder {public function find($id){} public function where($column,$value){}}
namespace App;
class Post {public string $title;}
class BaseUser extends \Illuminate\Database\Eloquent\Model {
    public function posts(){return $this->hasMany(Post::class);}
}
class Customer extends BaseUser {}
class Provider extends \Illuminate\Support\ServiceProvider {
    function boot() { $this->app->make(Post::class)->title; }
}
function work(Customer $customer){
    Customer::find(1);
    $customer->posts()->first()->title;
}
`, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, marker := range []string{"Customer::fi", "posts()->first()->ti", "make(Post::class)->ti"} {
			if Hover(v, idx, pos(marker)) == nil {
				t.Error(marker)
			}
		}
	})
}
