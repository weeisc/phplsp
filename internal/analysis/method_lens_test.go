package analysis

import (
	"context"
	"fmt"
	"testing"

	"github.com/weeisc/phplsp/internal/config"
	"github.com/weeisc/phplsp/internal/document"
	"github.com/weeisc/phplsp/internal/index"
)

func TestCommonMethodLens(t *testing.T) {
	idx := index.New(config.Default(), document.EncodingUTF16)
	mgr, err := document.NewManager(document.EncodingUTF16)
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.CloseAll()
	open := func(uri, text string) { mgr.Open(uri, 1, text); mgr.WithDocument(uri, idx.UpdateDocument) }
	const target = "file:///Job.php"
	open(target, "<?php class Job { public function handle() {} }")
	for i := 0; i < 70; i++ {
		open(fmt.Sprintf("file:///Other%d.php", i), fmt.Sprintf("<?php class Other%d { public function handle() {} }", i))
	}
	open("file:///User.php", `<?php
 use Illuminate\Support\Facades\Bus;
 (new Job())->handle();
 (new Job())?-> /* keep */ HANDLE();
 (new Other1())->handle();
 Bus::dispatched(Job::class)->sole()->handle();
 $last = Bus::dispatched(Job::class)->last();
 $last->handle();
 foreach (Bus::dispatched(Job::class) as $job) { $job->handle(); }
 `)
	bufs := mgr.OpenSnapshots()
	mgr.WithDocument(target, func(v document.View) {
		for _, lens := range CodeLenses(v, idx) {
			if lens.Range.Start.Character < 25 {
				continue
			}
			refs := References(v, idx, lens.Range.Start, false, bufs)
			if len(refs) != 5 {
				t.Errorf("got %d direct refs: %v", len(refs), refs)
			}
			r := ResolveLens(context.Background(), lens, v, idx, bufs)
			if r.Command == nil || r.Command.Title != "5 处引用" {
				t.Errorf("common method count %+v", r.Command)
			}
			return
		}
		t.Fatal("no method lens")
	})
}
