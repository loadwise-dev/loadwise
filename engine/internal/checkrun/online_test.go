package checkrun

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestDependencyLookupDoesNotLaunchAfterCancellation(t *testing.T) {
	lookupContext, stop := context.WithCancel(context.Background())
	stop()
	command, err := json.Marshal([]string{filepath.Join(t.TempDir(), "missing-helper.exe")})
	if err != nil {
		t.Fatal(err)
	}
	check := &Context{lookupContext: lookupContext, Getenv: func(name string) string {
		if name == dependencyHelperVariable {
			return string(command)
		}
		return ""
	}}
	scan, err := check.dependencyLookupOf("folder")()
	if err != nil || !scan.failed() || !strings.Contains(scan.failure, context.Canceled.Error()) {
		t.Fatalf("expected cancellation before startup, got %#v, %v", scan, err)
	}
}

func TestDependencyLookupOutputDrainsPastLimit(t *testing.T) {
	for _, chunks := range [][]string{{"ab", "cd"}, {"ab", "cde", "f"}, {"abcdef"}} {
		output := dependencyOutput{limit: 4}
		for _, chunk := range chunks {
			if count, err := output.Write([]byte(chunk)); count != len(chunk) || err != nil {
				t.Fatalf("draining %q wrote %d bytes: %v", chunk, count, err)
			}
		}
		if output.content.String() != "abcd" || output.overflow != (len(strings.Join(chunks, "")) > output.limit) {
			t.Fatalf("writing %q produced %q, overflow %t", chunks, output.content.String(), output.overflow)
		}
	}
}

func TestDependencyLookupStartsOncePerFolder(t *testing.T) {
	var starts atomic.Int32
	check := &Context{}
	check.Getenv = func(name string) string {
		if name == dependencyHelperVariable {
			// The entry must be visible before startup, even if callers
			// happen to run serially on this machine.
			if starts.Add(1) == 1 {
				if _, published := check.dependencyLookups.Load("first"); !published {
					t.Error("started the helper before reserving its folder")
				}
			}
		}
		// A missing command exercises startup without launching a real helper.
		return ""
	}
	const callers = 32
	begin := make(chan struct{})
	var group sync.WaitGroup
	lookups := make([]dependencyLookup, callers)
	for index := range lookups {
		group.Add(1)
		go func() {
			defer group.Done()
			<-begin
			lookups[index] = check.dependencyLookupOf("first")
		}()
	}
	close(begin)
	group.Wait()
	if got := starts.Load(); got != 1 {
		t.Fatalf("started %d lookups before collecting results, want 1", got)
	}
	first, err := lookups[0]()
	if err != nil || !first.failed() {
		t.Fatalf("expected a missing command failure, got %#v, %v", first, err)
	}
	for _, lookup := range lookups {
		if scan, err := lookup(); err != nil || scan != first {
			t.Fatalf("did not share lookup result: %#v, %v", scan, err)
		}
	}
	check.dependencyLookupOf("second")
	if got := starts.Load(); got != 2 {
		t.Fatalf("started %d lookups across two folders, want 2", got)
	}
}
