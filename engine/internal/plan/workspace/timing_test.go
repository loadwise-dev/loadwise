package workspace

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// replayLister answers each request once from the wrapped lister, then from memory, timing the first answers.
type replayLister struct {
	inner    Lister
	answers  map[string]Listing
	listing  time.Duration
	requests int
}

func (lister *replayLister) List(request ListRequest) (Listing, error) {
	key := request.Dir + "\x00" + strings.Join(request.Exclude, "\x00")
	if request.IsIgnored != nil {
		key += "\x00ignored"
	}
	if known, ok := lister.answers[key]; ok {
		return known, nil
	}
	started := time.Now()
	listing, err := lister.inner.List(request)
	lister.listing += time.Since(started)
	lister.requests++
	if err == nil {
		lister.answers[key] = listing
	}
	return listing, err
}

// TestDiscoveryTiming reports how long discovery takes on LOADWISE_PLAN_TIMING_REPO (default twenty) once the file
// listings are known, which is the part the lister does not decide.
func TestDiscoveryTiming(t *testing.T) {
	corpusDirectory := os.Getenv("LOADWISE_PLAN_CORPUS_DIR")
	if corpusDirectory == "" {
		t.Skip("set LOADWISE_PLAN_CORPUS_DIR")
	}
	repository := os.Getenv("LOADWISE_PLAN_TIMING_REPO")
	if repository == "" {
		repository = "twenty"
	}
	root := filepath.Join(corpusDirectory, repository)
	lister := &replayLister{inner: newSystemLister(root), answers: map[string]Listing{}}
	options := Options{Lister: lister, Flags: CheckFlags{SkipHiddenRules: true}}
	for run := range 3 {
		lister.listing, lister.requests = 0, 0
		started := time.Now()
		if _, err := Discover(root, options); err != nil {
			t.Fatal(err)
		}
		total := time.Since(started)
		t.Logf("run %d: %v total, %v in %d new listings, %v without them", run+1, total.Round(time.Millisecond),
			lister.listing.Round(time.Millisecond), lister.requests, (total - lister.listing).Round(time.Millisecond))
	}
}
