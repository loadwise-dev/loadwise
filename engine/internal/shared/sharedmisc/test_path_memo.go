package sharedmisc

import (
	"sync"
	"sync/atomic"
)

// testPathMemoLimit bounds each process-wide pattern memo. A long-lived engine process can classify paths from many
// scans; past the limit a lookup still answers, it only stops storing new spellings.
const testPathMemoLimit = 1 << 16

// patternMemo remembers a pure function of a path spelling. Only the pattern result is stored, never anything read
// from a file system, so a value cannot go stale between scans.
type patternMemo struct {
	values sync.Map
	stored atomic.Int64
	limit  int64
}

func (m *patternMemo) get(key string, compute func(string) TestPathKind) TestPathKind {
	if known, ok := m.values.Load(key); ok {
		return known.(TestPathKind)
	}
	value := compute(key)
	// Reserve a slot before storing so that concurrent callers cannot pass the limit together.
	if m.stored.Add(1) > m.limit {
		m.stored.Add(-1)
		return value
	}
	if _, loaded := m.values.LoadOrStore(key, value); loaded {
		m.stored.Add(-1)
	}
	return value
}

var (
	testDirectoryKinds = &patternMemo{limit: testPathMemoLimit}
	testNameKinds      = &patternMemo{limit: testPathMemoLimit}
)

// testNameKind classifies a base name by the file patterns, in the precedence classifyTestPath applies them:
// helper, then e2e, then test file.
func testNameKind(name string) TestPathKind {
	switch {
	case testHelperFilePattern.Test(name):
		return TestPathHelper
	case e2eFilePattern.Test(name):
		return TestPathE2E
	case testFilePattern.Test(name):
		return TestPathTestFile
	}
	return TestPathNone
}
