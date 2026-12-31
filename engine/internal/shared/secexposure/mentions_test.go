package secexposure

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func parseForMentions(name string, text string) *ast.SourceFile {
	options := ast.SourceFileParseOptions{FileName: name, Path: tspath.ToPath(name, "/", false)}
	return parser.ParseSourceFile(options, text, core.GetScriptKindFromFileName(name))
}

func TestFileMentionsAnswersPerFile(test *testing.T) {
	cryptoFile := parseForMentions("/a.ts", "import { createHash } from 'crypto';")
	plainFile := parseForMentions("/b.ts", "export const x = 1;")
	cases := []struct {
		file      *ast.SourceFile
		fragments []string
		want      bool
	}{
		{cryptoFile, []string{"crypto"}, true},
		{cryptoFile, []string{"jsonwebtoken", "crypto"}, true},
		{cryptoFile, []string{"jsonwebtoken"}, false},
		{plainFile, []string{"crypto"}, false},
		{plainFile, []string{"x = 1"}, true},
		{plainFile, nil, false},
	}
	for round := range 2 {
		for _, c := range cases {
			if got := FileMentions(c.file, c.fragments); got != c.want {
				test.Errorf("round %d: FileMentions(%s, %q) = %v, want %v", round, c.file.FileName(), c.fragments, got, c.want)
			}
		}
	}
}

func TestFileMentionsConcurrent(test *testing.T) {
	file := parseForMentions("/c.ts", "const crypto = require('crypto');")
	var group sync.WaitGroup
	for range 8 {
		group.Go(func() {
			for range 1000 {
				if !FileMentions(file, []string{"nope", "crypto"}) || FileMentions(file, []string{"nope"}) {
					test.Error("wrong concurrent answer")
					return
				}
			}
		})
	}
	group.Wait()
}

// More files than slots, so some share one and replace each other.
func TestFileMentionsWithSharedSlots(test *testing.T) {
	files := make([]*ast.SourceFile, 4*len(recentMentions))
	for index := range files {
		files[index] = parseForMentions("/slots.ts", fmt.Sprintf("export const name%04d = 1;", index))
	}
	for range 2 {
		for index, file := range files {
			own, next := fmt.Sprintf("name%04d", index), fmt.Sprintf("name%04d", index+1)
			if !FileMentions(file, []string{own}) || FileMentions(file, []string{next}) {
				test.Fatalf("file %d answers for another file", index)
			}
		}
	}
}

func BenchmarkFileMentions(benchmark *testing.B) {
	file := parseForMentions("/bench.ts", strings.Repeat("export const x = 1;\n", 200))
	benchmark.RunParallel(func(loop *testing.PB) {
		for loop.Next() {
			FileMentions(file, []string{"argon2", "pbkdf2", "scrypt"})
		}
	})
}

func TestFileMentionsDropsCollectedFiles(test *testing.T) {
	countEntries := func() int {
		count := 0
		mentionsByFile.Range(func(any, any) bool { count++; return true })
		return count
	}
	before := countEntries()
	for index := range 50 {
		file := parseForMentions("/gc.ts", strings.Repeat("x", index))
		FileMentions(file, []string{"x"})
	}
	deadline := time.Now().Add(5 * time.Second)
	for countEntries() > before && time.Now().Before(deadline) {
		runtime.GC()
		time.Sleep(10 * time.Millisecond)
	}
	if after := countEntries(); after > before {
		test.Errorf("%d entries remain for collected files", after-before)
	}
}
