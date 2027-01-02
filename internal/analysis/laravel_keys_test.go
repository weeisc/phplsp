package analysis

import (
	"context"
	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLaravelKeys(t *testing.T) {
	cfg := config.Default()
	cfg.RootPath = t.TempDir()
	path := func(name string) string { return filepath.Join(cfg.RootPath, filepath.FromSlash(name)) }
	write := func(name, src string) {
		if err := os.MkdirAll(filepath.Dir(path(name)), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path(name), []byte(src), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const calls = `<?php
 use Illuminate\Support\Facades\Config as Settings;
 env('DB_HOST');
 config('db.mysql.host');
 Settings::get('db.mysql.host');
 view("orders.detail");
 __('messages.saved');
 trans('messages.saved');
 __('Save now');
 route('admin.发货');
 route('legacy');
 $client->route('admin.发货');
 Notification::route('admin.发货', $address);
 Route::has('admin.发货');
 redirect()->route('admin.发货');
 to_route('admin.发货');
 View::make('orders/detail');
 Lang::get('messages.saved');
 /* route('admin.发货'); */
 route('api.sync');
 config('db.mysql.' . $key);
 config('missing', 'db.mysql.host');
 config('db.mysql.');
 env('');
 `
	write(".env.development", "export DB_HOST=never-display\n")
	write("config/db.php", `<?php return ['mysql'=>['host'=>env('DB_HOST')]];`)
	write("resources/views/orders/detail.blade.php", "<p>hello</p>")
	write("lang/en/messages.php", "<?php return ['saved'=>'OK'];")
	write("resources/lang/zh/messages.php", "<?php return ['saved'=>'成功'];")
	write("lang/en.json", `{"Save now":"Save"}`)
	write("routes/web.php", `<?php
 Route::name('admin.')->group(function(){
 Route::get('/demo', [Demo::class,'run'])->name('发货');
 });
 $router->group(['as'=>'api.'], function() use ($router) {
 $router->post('/sync', [Demo::class,'run'])->name('sync');
 });
 $router->post('/other', ['as'=>'legacy','uses'=>'Demo@other']);
 `)
	write("app/Calls.php", calls)
	cache := t.TempDir()
	idx := index.New(cfg, document.EncodingUTF16)
	idx.IndexWorkspaceContext(context.Background(), cache)
	idx = index.New(cfg, document.EncodingUTF16)
	if got := idx.IndexWorkspaceContext(context.Background(), cache); got.Hits == 0 {
		t.Fatal("no cache hits")
	}
	mgr, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.CloseAll()
	uri := config.PathToURI(path("app/Calls.php"))
	mgr.Open(uri, 1, calls)
	mgr.WithDocument(uri, idx.UpdateDocument)
	mgr.WithDocument(uri, func(v document.View) {
		pos := func(marker string) lsp.Position {
			off := strings.Index(calls, marker)
			if off < 0 {
				t.Fatal(marker)
			}
			return v.Lines.PositionFromOffset(off+len(marker), v.Encoding)
		}
		for _, tc := range []struct {
			marker, key, file string
			defs, refs        int
		}{
			{"env('DB", "DB_HOST", ".env.development", 1, 2},
			{"config('db.mysql.h", "db.mysql.host", "config/db.php", 1, 2},
			{"Settings::get('db.mysql.h", "db.mysql.host", "config/db.php", 1, 2},
			{`view("orders.d`, "orders.detail", "orders/detail.blade.php", 1, 2},
			{"__('messages.s", "messages.saved", "messages.php", 2, 3},
			{"trans('messages.s", "messages.saved", "messages.php", 2, 3},
			{"__('Save", "Save now", "lang/en.json", 1, 1},
			{"route('admin.发", "admin.发货", "routes/web.php", 1, 4},
			{"route('api.s", "api.sync", "routes/web.php", 1, 1},
			{"route('leg", "legacy", "routes/web.php", 1, 1},
		} {
			p := pos(tc.marker)
			if d := Definition(v, idx, p); len(d) != tc.defs || !strings.HasSuffix(d[0].URI, tc.file) {
				t.Errorf("%s definitions %v", tc.key, d)
			}
			if h := Hover(v, idx, p); h == nil || !strings.Contains(h.Contents.Value, tc.key) || strings.Contains(h.Contents.Value, "never-display") {
				t.Errorf("%s hover %+v", tc.key, h)
			}
			found := false
			for _, item := range Completion(v, idx, cfg.PHPVersion, p).Items {
				if item.Label == tc.key {
					found = true
				}
			}
			if !found {
				t.Errorf("no completion for %s", tc.key)
			}
			for _, incl := range []bool{true, false} {
				want := tc.refs
				if incl {
					want += tc.defs
				}
				if r := References(v, idx, p, incl, nil); len(r) != want {
					t.Errorf("%s references %v want %d", tc.key, r, want)
				}
			}
		}
		for _, marker := range []string{"$client->route('admin.发", "config('db.mysql.' .", "'missing', 'db.mysql.h"} {
			if d := Definition(v, idx, pos(marker)); len(d) > 0 {
				t.Errorf("false match %s %v", marker, d)
			}
		}
	})

	envURI := config.PathToURI(path(".env"))
	write(".env", "DB_HOST=secret\nCERT=\"first\nFAKE_KEY=not_a_key\nlast\"\nAPP_ENV=local\n")
	idx.RefreshWatchedFile(envURI, false)
	if names := idx.LaravelNames("env", "FAKE"); len(names) != 0 {
		t.Errorf("value leaked as key: %v", names)
	}
	if names := idx.LaravelNames("env", "APP_"); len(names) != 1 {
		t.Errorf("missed next environment key: %v", names)
	}
	mgr.WithDocument(uri, func(v document.View) {
		p := v.Lines.PositionFromOffset(strings.Index(calls, "DB_HOST")+1, v.Encoding)
		if defs := Definition(v, idx, p); len(defs) != 1 || defs[0].URI != envURI {
			t.Errorf("active env %v", defs)
		}
	})
	idx.RefreshWatchedFile(envURI, true)
	if len(idx.LaravelNames("env", "APP_")) != 0 {
		t.Error("deleted env keys survived")
	}
	for i, tc := range []struct{ call, want string }{
		{"env('')", "DB_HOST"}, {"config('db.mysql.')", "db.mysql.host"}, {"route('admin.')", "admin.发货"},
		{"config('db.my", "db.mysql.host"}, {"view('orders/", "orders.detail"},
	} {
		line := "<?php " + tc.call
		mgr.Open(uri, i+2, line)
		mgr.WithDocument(uri, idx.UpdateDocument)
		mgr.WithDocument(uri, func(v document.View) {
			end := len(strings.TrimSuffix(line, "')"))
			p := v.Lines.PositionFromOffset(end, v.Encoding)
			for _, item := range Completion(v, idx, cfg.PHPVersion, p).Items {
				if item.Label == tc.want && item.TextEdit != nil && item.TextEdit.Range.End == p {
					return
				}
			}
			t.Errorf("missing replacement for %s", line)
		})
	}
	dbURI := config.PathToURI(path("config/db.php"))
	mgr.Open(dbURI, 1, "<?php return ['pgsql'=>['host'=>'localhost']];")
	mgr.WithDocument(dbURI, idx.UpdateDocument)
	if len(idx.LaravelNames("config", "db.mysql")) != 0 || len(idx.LaravelNames("config", "db.pgsql.host")) != 1 {
		t.Error("stale config keys")
	}
	idx.ReloadFile(dbURI)
	if len(idx.LaravelNames("config", "db.mysql.host")) != 1 {
		t.Error("failed to restore disk keys")
	}
	if len(idx.LaravelLocations(index.LaravelKey{Kind: "config", Name: "db.mysql.host"}, false, true)) != 0 {
		t.Error("stale call locations")
	}
}
