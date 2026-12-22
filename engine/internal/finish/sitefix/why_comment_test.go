package sitefix

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestTheWhyCommentGoesAboveDecoratorsAndInsertedHelpers(t *testing.T) {
	const rule = "database-error-in-response"
	comment := WhyComment(rule)
	if comment == "" {
		t.Fatal("the rule has no comment")
	}
	commented := func(text string, edit Edit, site string) string {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/a.ts", Path: "/a.ts"}, text, core.ScriptKindTS)
		file := NewFile("a.ts", "/a.ts", text, source)
		result := WithWhyComment(rule, file, []Edit{edit}, strings.Index(text, site), false)
		applied, position := "", 0
		slices.SortStableFunc(result.Edits, func(left, right HunkEdit) int { return left.Start - right.Start })
		for _, hunk := range result.Edits {
			applied += text[position:hunk.Start] + hunk.NewText
			position = hunk.End
		}
		return applied + text[position:]
	}
	indented := "  " + strings.ReplaceAll(comment, "\n", "\n  ") + "\n"

	decorated := "class Controller {\n  @Get()\n  find(id: string) {}\n}\n"
	start := strings.Index(decorated, "id: string")
	got := commented(decorated, Edit{Start: start, End: start + len("id: string"), NewText: "{ id }: { id: string }"}, "id: string")
	if want := "class Controller {\n" + indented + "  @Get()\n  find({ id }: { id: string }) {}\n}\n"; got != want {
		t.Errorf("decorated member:\n%s", got)
	}

	hit := "const hit = ids.includes(1);\n"
	got = commented(hit, Edit{Start: 0, End: 0, NewText: "const set = new Set(ids);\n"}, "ids.includes")
	if want := comment + "\nconst set = new Set(ids);\n" + hit; got != want {
		t.Errorf("inserted helper:\n%s", got)
	}
}
