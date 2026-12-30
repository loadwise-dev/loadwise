package source

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestSerialLiteralKeepsBindingsAndComments(t *testing.T) {
	const pair = "[await one(), await two()]"
	const sibling = "function other(Promise) { return Promise; }\n"
	sourcetest.RunSiteCases(t, "serial-awaits-in-literal", serialLiteralBuilder(nil), []sourcetest.SiteCase{
		{
			Name: "shadowed array", File: "load.ts", Target: "one()",
			Code: "async function load(Promise) { return " + pair + "; }",
		},
		{
			Name: "shadowed hoist", File: "load.ts", Target: "one()",
			Code: "async function load({Promise}) {\n  return {a: await one(), b: await two()};\n}",
		},
		{
			Name: "comment between results", File: "load.ts", Target: "one()",
			Code: "async function load() {\n  return [await one(), /* audit order */ await two()];\n}",
		},
		{
			Name: "comment before hoisted operand", File: "load.ts", Target: "one()",
			Code: "async function load() {\n  return {a: await /* keep */ one(), b: await two()};\n}",
		},
		{
			Name: "global promise", File: "load.ts", Target: "one()",
			Code:          sibling + "async function load() { return " + pair + "; }",
			Want:          sibling + "async function load() { return await Promise.all([one(), two()]); }",
			RequireReview: true,
		},
	})
}
