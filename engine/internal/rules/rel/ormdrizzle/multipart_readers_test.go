package ormdrizzle

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestContentLengthKeyUnwrapsEachConstAlias(t *testing.T) {
	const source = `const original = ('Content-Length' as const);
const alias = ((original) as string);
const unrelated = ('Content-Type' as const);
read(alias, unrelated);`
	project := testprogram.New(t, map[string]string{"request.ts": source})
	arguments := project.File(t, "request.ts").Statements.Nodes[3].Expression().Arguments()
	if !isContentLengthKey(arguments[0], project.Checker) || isContentLengthKey(arguments[1], project.Checker) {
		t.Error("expected only the aliased Content-Length header")
	}
}
