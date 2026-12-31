package scopemongoose

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Mongoose applies a hook registered with a regular expression to every operation name it matches.
func TestPreHookRegisteredByPattern(t *testing.T) {
	cases := []struct {
		events    string
		operation string
		want      schemaCallKind
	}{
		{`/^find/`, "find", schemaCallHook},
		{`/^find/`, "findOneAndUpdate", schemaCallHook},
		{`/^FIND/i`, "find", schemaCallHook},
		{`/^find/g`, "findOne", schemaCallHook},
		{`/^find/`, "updateMany", ""},
		{`/One$/`, "find", ""},
		{`["save", /^find/]`, "find", schemaCallHook},
		{`["find", "findOne"]`, "findOne", schemaCallHook},
		{`["save"]`, "find", ""},
		{`/(?<=a/`, "find", schemaCallOpaque},
		{`event`, "find", schemaCallOpaque},
	}
	for _, test := range cases {
		project := testprogram.New(t, map[string]string{"model.ts": "declare const schema: any;\ndeclare const event: string;\nschema.pre(" + test.events + ", function () {});"})
		call := testprogram.Find(project.File(t, "model.ts"), ast.IsCallExpression)
		if got := preHookRegistration(call, test.operation, true).kind; got != test.want {
			t.Errorf("pre(%s) for %s = %q, want %q", test.events, test.operation, got, test.want)
		}
	}
}
