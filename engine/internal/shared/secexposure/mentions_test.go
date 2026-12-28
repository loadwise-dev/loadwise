package secexposure

import (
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
