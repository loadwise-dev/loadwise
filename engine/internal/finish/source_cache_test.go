package finish

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

type delayedSources struct {
	memorySources
	started chan struct{}
	release chan struct{}
	reads   atomic.Int32
}

func (s *delayedSources) Read(path string) (string, bool) {
	if path == `C:\repo\first.ts` {
		if s.reads.Add(1) == 1 {
			close(s.started)
		}
		<-s.release
	}
	return s.memorySources.Read(path)
}

func TestLoaderSeparatesFileReads(t *testing.T) {
	sources := &delayedSources{
		memorySources: memorySources{`C:\repo\first.ts`: "const first = 1", `C:\repo\next.ts`: "const next = 1"},
		started:       make(chan struct{}), release: make(chan struct{}),
	}
	env := Env{Cwd: `C:\repo`, Path: nodepath.Win32, Sources: sources}
	loader := env.Loader()
	first := make(chan *sitefix.File, 2)
	next := make(chan *sitefix.File, 1)
	go func() { first <- loader.Load("first.ts") }()
	<-sources.started
	go func() { first <- loader.Load("FIRST.ts") }()
	go func() { next <- loader.Load("next.ts") }()
	select {
	case loaded := <-next:
		if loaded == nil {
			t.Error("failed to load independent file")
		}
	case <-time.After(2 * time.Second):
		t.Error("independent file blocked by first read")
	}
	close(sources.release)
	left, right := <-first, <-first
	if left == nil || left != right || sources.reads.Load() != 1 {
		t.Error("aliases did not share a single result")
	}
}

type reviewedSources struct {
	memorySources
	tree     *ast.SourceFile
	requests int
}

func (s *reviewedSources) Tree(string) *ast.SourceFile {
	s.requests++
	return s.tree
}

func TestReviewReusesMatchingTreeOnly(t *testing.T) {
	const text = "// loadwise-reviewed example -- keep\nrun()"
	for _, cached := range []string{text, "/* no directives */"} {
		sources := &reviewedSources{memorySources: memorySources{"/repo/a.ts": "\uFEFF" + text}, tree: parseWithKind("/repo/a.ts", cached, core.ScriptKindTS)}
		env := Env{Cwd: "/repo", Sources: sources}
		finding := jsv.NewObject(jsv.Member{Key: "ruleId", Value: "example"}, jsv.Member{Key: "file", Value: "a.ts"}, jsv.Member{Key: "line", Value: 2.0})
		env.ApplyReviewDirectives([]*jsv.Object{finding, finding.Clone()}, env.Cwd)
		if sources.requests != 1 || finding.Str("contextualReason") != "Reviewed in source: keep" {
			t.Errorf("cached %q: %d tree requests, reason %q", cached, sources.requests, finding.Str("contextualReason"))
		}
		if got := env.ListReviewDirectives("a.ts", text); len(got) != 1 || sources.requests != 2 {
			t.Errorf("cached %q: %d tree requests, directives %v", cached, sources.requests, got)
		}
	}
	if got := (&Env{}).ListReviewDirectives("a.ts", text); len(got) != 1 {
		t.Errorf("directives without session: %v", got)
	}
}
