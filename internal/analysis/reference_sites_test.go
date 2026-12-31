package analysis

import (
	"context"
	"strings"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
	"github.com/weeisc/phplsp/internal/lsp"
)

func TestReferenceSitesRoutes(t *testing.T) {
	idx := index.New(config.Default(), document.EncodingUTF16)
	mgr, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.CloseAll()
	const target = "file:///Orders.php"
	const routes = "file:///routes.php"
	const src = `<?php namespace Api;
 class Orders {
 public function sync(){}
 public function __invoke(){}
 }
 class Other { public function sync(){} }
 `
	const calls = `<?php
 use Illuminate\Support\Facades\Route as R;
 use Api\Orders;
 R::post('/🚚', /* action */ [Orders::class,'sync']);
 R::get('/a', ['uses'=>'Api\\Orders@sync']);
 R::get('/b', Orders::class.'@sync');
 R::controller(Orders::class)->group(function(){ R::get('sync','SYNC'); });
 R::get('/c', Orders::class);
 R::get('/d', 'Api\Orders');
 R::get('/e', ['Api\Orders','sync']);
 R::get('/u', ['uses'=>'Api\Orders']);
 R::get('/v', ['uses'=>Orders::class]);
 R::get('/f', [\Api\Other::class,'sync']);
 $client->post('/g',[Orders::class,'sync']);
 $data=[Orders::class,'sync'];
 `
	mgr.Open(target, 1, src)
	mgr.WithDocument(target, idx.UpdateDocument)
	mgr.Open(routes, 1, calls)
	mgr.WithDocument(routes, idx.UpdateDocument)
	bufs := mgr.OpenSnapshots()
	sites := map[lsp.Position]uint32{}
	mgr.WithDocument(target, func(v document.View) {
		for _, lens := range CodeLenses(v, idx) {
			line := lens.Range.Start.Line
			if line != 2 && line != 3 {
				continue
			}

			want := 5
			if line == 3 {
				want = 4
			}
			refs := References(v, idx, lens.Range.Start, false, bufs)
			if len(refs) != want {
				t.Errorf("line %d want %d refs, got %v", line, want, refs)
			}
			for _, ref := range refs {
				if ref.URI != routes || ref.Range.Start.Line >= 12 {
					t.Errorf("unrelated location %v", ref)
				}
				sites[ref.Range.Start] = line
			}
			r := ResolveLens(context.Background(), lens, v, idx, bufs)
			if line == 2 && (r.Command == nil || r.Command.Title != "5 处引用") {
				t.Errorf("wrong lens %v", r.Command)
			}
		}
	})
	if len(sites) != 9 {
		t.Fatalf("expected 9 distinct sites, got %d", len(sites))
	}
	mgr.WithDocument(routes, func(v document.View) {
		for p, line := range sites {
			if d := Definition(v, idx, p); len(d) != 1 || d[0].URI != target || d[0].Range.Start.Line != line {
				t.Errorf("wrong target at %v: %v", p, d)
			}
		}
		const marker = "'/e', ['Api\\Ord"
		p := v.Lines.PositionFromOffset(strings.Index(calls, marker)+len(marker), v.Encoding)
		if d := Definition(v, idx, p); len(d) != 1 || d[0].URI != target || d[0].Range.Start.Line != 1 {
			t.Errorf("missing controller jump: %v", d)
		}
	})
	mgr.Open(routes, 2, "<?php")
	mgr.WithDocument(routes, idx.UpdateDocument)
	if got := idx.MemberCandidates("sync"); len(got) != 0 {
		t.Errorf("stale actions: %v", got)
	}
}

func TestReferenceSitesSymbols(t *testing.T) {
	withPHP(t, `<?php
 namespace Domain;
 class User { public function send(){} }
 class Bot { public function send(){} }
 class Other { public function send(){} }
 namespace Client;
 use Domain\User as Person;
 use Domain\Bot;
 /** @param array<Person> $users Person */
 function visit(Person $p){}
 /** @see \Domain\User::send() */
 /** @throws Person */
 // Person::send()
 function both(Person|Bot $r){$r->send();}
 (new Person())->send();
 (new \Domain\Other())->send();
 `, func(v document.View, idx *index.Index, pos func(string) lsp.Position) {
		for _, tc := range []struct {
			marker  string
			include bool
			want    int
		}{
			{"class Us", false, 7},
			{"User { public function se", false, 3},
			{"Bot { public function se", false, 1},
			{"Other { public function se", false, 1},
			{"$r->se", false, 3},
			{"$r->se", true, 5},
		} {
			if refs := References(v, idx, pos(tc.marker), tc.include, nil); len(refs) != tc.want {
				t.Errorf("%s decl=%v want %d, got %v", tc.marker, tc.include, tc.want, refs)
			}
		}
	})
}
