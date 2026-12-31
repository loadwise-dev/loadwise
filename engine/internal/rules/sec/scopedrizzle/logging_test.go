package scopedrizzle

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestLoggedSecretVariablesAndDevelopmentOnlyLogs(t *testing.T) {
	for source, want := range map[string][]string{
		"console.log(process.env.JWT_SECRET);":                                               {""},
		"console.log(`key ${process.env['STRIPE_API_KEY']}`);":                               {""},
		"console.log({ value: process.env.DATABASE_PASSWORD });":                             {""},
		"console.log(process.env.TOKEN_URL, process.env.NODE_ENV);":                          {},
		"console.log(process.env.NEXT_PUBLIC_MAPBOX_TOKEN);":                                 {},
		"console.log(!!process.env.JWT_SECRET, typeof process.env.JWT_SECRET);":              {},
		"const process = { env: { JWT_SECRET: 'x' } }; console.log(process.env.JWT_SECRET);": {},
		"if (process.env.NODE_ENV === 'development') { console.info(token); }":               {nonProductionReason},
		"if (process.env.NODE_ENV === 'production') { console.info(token); }":                {""},
		"console.info(token);": {""},
	} {
		project := testprogram.New(t, map[string]string{"main.ts": "export function handle(token: string) { " + source + " }"})
		file := project.File(t, "main.ts")
		reasons := []string{}
		context := currentContext(&rule.Context{
			Scan: project.Engine.Scan, Program: project.Engine, Checker: project.Checker, File: file,
			Reporter: func(_ *rule.Context, report rule.Report) { reasons = append(reasons, report.ContextualReason) },
		})
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				loggingCheck(node, context)
			}
		})
		if !slices.Equal(reasons, want) {
			t.Errorf("%s: reasons %q, want %q", source, reasons, want)
		}
	}
}
