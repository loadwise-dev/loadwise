package polyglot

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCanceledEarlyGoRetryDoesNotStartTheRetryBudget(t *testing.T) {
	root := t.TempDir()
	const name = "large.go"
	const line = "// a long comment\n"
	content := strings.Repeat(line, largeGoEarlyLines+1)
	if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	scanner := &scan{ctx: ctx, request: Request{Root: root}}
	scanner.startEarlyLargeGo("", []string{name})
	retry := scanner.largeGoEarly[name]
	if retry == nil {
		t.Fatal("expected a queued retry for the large file")
	}
	<-retry.done
	if retry.panicked != nil || !scanner.largeGoDeadline.IsZero() {
		t.Fatalf("canceled retry started work: deadline %v, panic %v", scanner.largeGoDeadline, retry.panicked)
	}
}

func TestLargeGoRetryUsesEarlyResult(t *testing.T) {
	early := &earlyRetry{done: make(chan struct{}), matches: []*match{{}}}
	close(early.done)
	s := &scan{largeGoEarly: map[string]*earlyRetry{"big.go": early}}
	if got := s.largeGoRetry("", "big.go"); len(got) != 1 {
		t.Fatalf("expected the early result, got %#v", got)
	}
}

func TestStartEarlyLargeGoSkipsSmallFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "small.go"), []byte("package a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &scan{ctx: t.Context(), request: Request{Root: root}}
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
	tall := []byte("package a\n" + strings.Repeat("// a comment\n", largeGoEarlyBytes/12))
	blank := []byte("package a\n" + strings.Repeat("\n", largeGoEarlyLines))
	for name, content := range map[string][]byte{"wide.go": append(wide, "\"\n"...), "tall.go": tall, "blank.go": blank} {
		if err := os.WriteFile(filepath.Join(root, name), content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := &scan{ctx: t.Context(), request: Request{Root: root}}
	s.startEarlyLargeGo("", []string{"wide.go", "blank.go", "tall.go"})
	if _, started := s.largeGoEarly["wide.go"]; started {
		t.Fatal("a file ast-grep parses (few lines, many bytes) must not start an early retry")
	}
	if _, started := s.largeGoEarly["blank.go"]; started {
		t.Fatal("a file ast-grep parses (many lines, few bytes) must not start an early retry")
	}
	early, started := s.largeGoEarly["tall.go"]
	if !started {
		t.Fatal("a file over both of ast-grep's limits must start an early retry")
	}
	<-early.done
}
