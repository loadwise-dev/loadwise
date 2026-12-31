package checkrun

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func lockedProject(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for name, contents := range map[string]string{
		"package.json": `{"dependencies":{"left-pad":"1.0.0"}}`,
		"package-lock.json": `{"lockfileVersion":3,"packages":{"":{"dependencies":{"left-pad":"1.0.0"}},` +
			`"node_modules/left-pad":{"version":"1.0.0"}}}`,
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestDependencyLookupDoesNotStartAfterCancellation(t *testing.T) {
	lookupContext, stop := context.WithCancel(context.Background())
	stop()
	check := &Context{lookupContext: lookupContext, Getenv: func(string) string { return "" }}
	scan, err := check.dependencyLookupOf("folder")()
	if err != nil || !scan.failed() || !strings.Contains(scan.failure, context.Canceled.Error()) {
		t.Fatalf("expected cancellation before startup, got %#v, %v", scan, err)
	}
}

func TestDependencyLookupIsSharedAndEndsWithTheCheck(t *testing.T) {
	var requests atomic.Int32
	// Unread until the check gives up, so only cancellation can end the lookup.
	released := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
		requests.Add(1)
		select {
		case <-request.Context().Done():
		case <-released:
		}
	}))
	defer server.Close()
	defer close(released)
	directory := lockedProject(t)
	lookupContext, stop := context.WithCancel(context.Background())
	defer stop()
	check := &Context{Options: Options{Getenv: func(string) string { return "" }}, lookupContext: lookupContext,
		Getenv: func(name string) string {
			if name == "LOADWISE_OSV_URL" {
				return server.URL
			}
			return ""
		}}
	const callers = 16
	lookups := make([]dependencyLookup, callers)
	var group sync.WaitGroup
	for index := range lookups {
		group.Go(func() { lookups[index] = check.dependencyLookupOf(directory) })
	}
	group.Wait()
	for requests.Load() == 0 {
		time.Sleep(time.Millisecond)
	}
	stop()
	cancelled := time.Now()
	first, err := lookups[0]()
	// Without the check's context the lookup would only end at its own time limit.
	if waited := time.Since(cancelled); waited > 10*time.Second {
		t.Fatalf("the lookup outlived the check by %v", waited)
	}
	if err != nil || !first.failed() {
		t.Fatalf("expected the cancelled lookup to fail, got %#v, %v", first, err)
	}
	for _, lookup := range lookups {
		if scan, err := lookup(); err != nil || scan != first {
			t.Fatalf("did not share the lookup: %#v, %v", scan, err)
		}
	}
	if requests.Load() != 1 {
		t.Fatalf("sent %d requests, want 1", requests.Load())
	}
}
