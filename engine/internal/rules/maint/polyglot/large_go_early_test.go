package polyglot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLargeGoRetryUsesEarlyResult(t *testing.T) {
	early := &earlyRetry{done: make(chan struct{}), result: retryResult{matches: []*match{{}}}}
	close(early.done)
	s := &scan{largeGoEarly: map[string]*earlyRetry{"big.go": early}}
	if got := s.largeGoRetry("", "big.go"); len(got.matches) != 1 {
		t.Fatalf("expected the early result, got %#v", got)
	}
}

func TestStartEarlyLargeGoSkipsSmallFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "small.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &scan{request: Request{Root: root}}
	s.startEarlyLargeGo("", []string{"small.go", "missing.go"})
	if len(s.largeGoEarly) != 0 {
		t.Fatalf("small and missing files must not start early retries: %v", s.largeGoEarly)
	}
}

func TestStartEarlyLargeGoFollowsAstGrepLineLimit(t *testing.T) {
	root := t.TempDir()
	wide := append([]byte("package a\nvar x = \""), make([]byte, 4*largeGoEarlyLines)...)
	for index := range wide[19:] {
		wide[19+index] = 'x'
	}
	tall := []byte("package a\n" + strings.Repeat("\n", largeGoEarlyLines))
	for name, content := range map[string][]byte{"wide.go": append(wide, "\"\n"...), "tall.go": tall} {
		if err := os.WriteFile(filepath.Join(root, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := &scan{request: Request{Root: root}}
	s.startEarlyLargeGo("", []string{"wide.go", "tall.go"})
	if _, started := s.largeGoEarly["wide.go"]; started {
		t.Fatal("a file ast-grep parses (few lines, many bytes) must not start an early retry")
	}
	early, started := s.largeGoEarly["tall.go"]
	if !started {
		t.Fatal("a file over ast-grep's line limit must start an early retry")
	}
	<-early.done
}
