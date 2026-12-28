package replay

import (
	"sync"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

func TestFollowedIgnoresQueriesAfterFinished(t *testing.T) {
	var queries followed
	if got := queries.finished(); got != nil {
		t.Fatalf("finished() = %v, want nil", got)
	}
	queries.follow(observed.Query{
		Runner:    "git",
		Directory: t.TempDir(),
		Args:      []string{"status", "--porcelain"},
	})
	if got := queries.finished(); len(got) != 0 {
		t.Fatalf("queries after finished() = %v, want empty", got)
	}
}

func TestStoreRecordedClosesFollowedWithoutWaitGroupRace(t *testing.T) {
	observed.Start()
	attempt := &Attempt{}
	attempt.started = attempt.started.Add(-1)
	observed.Follow(attempt.queries.follow)

	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			for range 100 {
				observed.Asking("git", t.TempDir(), []string{"status"}, "")
			}
		})
	}
	_ = attempt.storeRecorded(Outcome{Code: 2})
	wg.Wait()
	if observed.Active() {
		t.Fatal("expected observed recording to be stopped")
	}
}
