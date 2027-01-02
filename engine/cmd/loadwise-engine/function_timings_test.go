package main

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/functioncache"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestFunctionFactTimingWork(t *testing.T) {
	work := protocol.Timings{Parses: 2, FileLoads: 3}
	check := func(index *functioncache.Index, want string) {
		t.Helper()
		line, err := marshalTimingWork(work, index)
		if err != nil || string(line) != want {
			t.Fatalf("work line %s (%v), want %s", line, err, want)
		}
	}
	check(nil, `{"parses":2,"fileLoads":3}`)
	previous := functioncache.New(nil)
	check(previous, `{"parses":2,"fileLoads":3,"functionFacts":{"previous":0,"reused":0,"recorded":0}}`)

	parse := func(extra string) *ast.SourceFile {
		const path = "/service.ts"
		body := "{ let count = 0;" + strings.Repeat("count += 1;", 32) + "return count; }"
		text := "export function first() " + body + "\nexport function second() " + extra + body
		return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: path, Path: path}, text, core.ScriptKindTS)
	}
	before := parse("")
	for _, declaration := range before.Statements.Nodes {
		previous.Remember(before, declaration, functioncache.NoSuspiciousLogic)
	}
	check(previous, `{"parses":2,"fileLoads":3,"functionFacts":{"previous":0,"reused":0,"recorded":2}}`)

	current := functioncache.New(previous.Encode())
	after := parse("/* edited */ ")
	first, second := after.Statements.Nodes[0], after.Statements.Nodes[1]
	if !current.Unchanged(after, first, functioncache.NoSuspiciousLogic) ||
		current.Unchanged(after, second, functioncache.NoSuspiciousLogic) {
		t.Fatal("expected only the unchanged declaration to reuse a fact")
	}
	current.Remember(after, second, functioncache.NoSuspiciousLogic)
	current.Remember(after, second, functioncache.NoRejectionHandlers)
	check(current, `{"parses":2,"fileLoads":3,"functionFacts":{"previous":2,"reused":1,"recorded":3}}`)
}
