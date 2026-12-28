package polyglot

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type failingDeadline struct{ context.Context }

func (failingDeadline) Deadline() (time.Time, bool) { panic("synthetic deadline failure") }

func TestEarlyRetryPropagatesWorkerPanic(t *testing.T) {
	root := t.TempDir()
	const filename = "early.go"
	content := bytes.Repeat([]byte("// long Go source line\n"), largeGoEarlyLines+1)
	if err := os.WriteFile(filepath.Join(root, filename), content, 0o600); err != nil {
		t.Fatal(err)
	}
	scanner := &scan{ctx: failingDeadline{t.Context()}, request: Request{Root: root}}
	scanner.startEarlyLargeGo("", []string{filename})
	if scanner.largeGoEarly[filename] == nil {
		t.Fatal("expected early retry")
	}
	defer func() {
		if got := recover(); got != "synthetic deadline failure" {
			t.Errorf("caller caught %v", got)
		}
	}()
	scanner.largeGoRetry("", filename)
}

func TestRetriesPropagateWorkerPanic(t *testing.T) {
	for _, first := range []string{"single.go", "first.go"} {
		t.Run(first, func(t *testing.T) {
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, first), []byte("package test\n"), 0600); err != nil {
				t.Fatal(err)
			}
			scanner := &scan{ctx: failingDeadline{t.Context()}, request: Request{Root: root}}
			output := &batchOutput{unverifiedOrder: []string{first}, unverified: map[string]string{first: "fileTooLarge"}}
			if first == "first.go" {
				output.unverifiedOrder = append(output.unverifiedOrder, "other.go")
				output.unverified["other.go"] = "fileTooLarge"
			}
			defer func() {
				if got := recover(); got != "synthetic deadline failure" {
					t.Errorf("caller caught %v", got)
				}
			}()
			scanner.prepareBatchRetries(&language{Name: "Go"}, output)
		})
	}
}
