package pgquery

import (
	"context"
	"strings"
	"testing"

	"github.com/tetratelabs/wazero/api"
)

// Force allocation failures without actually exhausting the parser's heap.
type pointerResult struct {
	api.Function
	pointer uint64
}

func (result pointerResult) Call(context.Context, ...uint64) ([]uint64, error) {
	return []uint64{result.pointer}, nil
}

func TestUnusableParseInstanceIsDiscarded(t *testing.T) {
	requireWasm(t)
	if err := Load(); err != nil {
		t.Fatal(err)
	}
	const query = "SELECT 1"
	const emptyResult = 128
	for _, tc := range []struct {
		name          string
		spaceForQuery int
		resultPointer uint64
		wantError     string
	}{
		{"null allocation", 0, 0, "Failed to allocate memory for query"},
		{"query write", 1, 0, "Failed to allocate memory for query"},
		{"terminator write", len(query), 0, "Failed to allocate memory for query"},
		{"null result", len(query) + 1, 0, "Failed to parse query: memory allocation failed"},
		{"null tree", len(query) + 1, emptyResult, "libpg_query returned no parse tree:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inst, err := shared.newInstance()
			if err != nil {
				t.Fatal(err)
			}
			defer inst.module.Close(background)
			var queryPointer uint32
			if tc.spaceForQuery != 0 {
				queryPointer = inst.memory.Size() - uint32(tc.spaceForQuery)
			}
			inst.malloc = pointerResult{pointer: uint64(queryPointer)}
			inst.parseQueryRaw = pointerResult{pointer: tc.resultPointer}
			inst.free, inst.freeParseResult = pointerResult{}, pointerResult{}
			// A result with neither a parse tree nor a SQL error.
			if !inst.memory.Write(emptyResult, make([]byte, 12)) {
				t.Fatal("missing result space")
			}
			tree, err := inst.parseSync(query)
			var pool loader
			pool.release(inst)
			if tree != "" || err == nil || !strings.HasPrefix(err.Error(), tc.wantError) {
				t.Errorf("tree %q, err %v, want %q", tree, err, tc.wantError)
			}
			if !inst.module.IsClosed() || pool.failures != 1 || len(pool.idle) != 0 {
				t.Fatal("failed parser was not closed and counted")
			}
		})
	}
}

func TestPoolRetainsOnlyNormalReusableInstances(t *testing.T) {
	requireWasm(t)
	if err := Load(); err != nil {
		t.Fatal(err)
	}
	var pool loader
	inst, err := shared.newInstance()
	if err != nil {
		t.Fatal(err)
	}
	defer inst.module.Close(background)
	if _, err := inst.parseSync("SELECT FROM"); err == nil {
		t.Fatal("expected a syntax error")
	}
	pool.release(inst)
	if len(pool.idle) != 1 || pool.idle[0] != inst || pool.failures != 0 {
		t.Fatal("ordinary syntax error discarded the parser")
	}
	reused, err := pool.acquire()
	if err != nil || reused != inst {
		t.Fatal("expected to reuse the same parser")
	}
	if _, err := reused.parseSync("SELECT 1"); err != nil {
		t.Fatal(err)
	}
	if _, ok := reused.memory.Grow((maxIdleHeapBytes-reused.memory.Size())/wasmPageSize + 1); !ok {
		t.Fatal("could not grow parser memory")
	}
	pool.release(reused)
	if !reused.module.IsClosed() || len(pool.idle) != 0 || pool.failures != 0 {
		t.Fatal("oversized parser should be closed without counting a failure")
	}
}

func TestPoolClosesSurplusInstances(t *testing.T) {
	requireWasm(t)
	if err := Load(); err != nil {
		t.Fatal(err)
	}
	pool := loader{idle: make([]*instance, maxIdleInstances)}
	inst, err := shared.newInstance()
	if err != nil {
		t.Fatal(err)
	}
	defer inst.module.Close(background)
	pool.release(inst)
	if !inst.module.IsClosed() || len(pool.idle) != maxIdleInstances || pool.failures != 0 {
		t.Fatal("full pool should close the extra instance without counting a failure")
	}
}

func BenchmarkParseSyncSelect(b *testing.B) {
	if err := Load(); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := ParseSync("SELECT id, name FROM users WHERE active ORDER BY id"); err != nil {
			b.Fatal(err)
		}
	}
}
