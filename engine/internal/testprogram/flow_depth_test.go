package testprogram_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

const flowDeclarations = "declare function near(value: unknown): void; declare function far(value: unknown): void;\n" +
	"declare const c: boolean; declare function g(): string | number;\n"

func argumentTypes(t *testing.T, source string, calls ...string) map[string]string {
	t.Helper()
	project := testprogram.New(t, map[string]string{"a.ts": flowDeclarations + source + "export {};\n"})
	types := map[string]string{}
	for _, call := range calls {
		argument := testprogram.SinkArgument(t, project.File(t, "a.ts"), call)
		types[call] = project.Checker.TypeToString(project.Checker.GetTypeAtLocation(argument))
	}
	return types
}

func TestTheTypeOfADeepReferenceDoesNotDependOnEarlierQuestions(t *testing.T) {
	const loop = "while (c) { near(x); if (c) x = g(); }\n"
	const nullable = "let x: string | number | null = null;\n"
	ifs := strings.Repeat("if (c) { g(); }\n", 700)
	chains := strings.Repeat("o?.a?.b;\n", 500)
	for name, source := range map[string]string{
		"module": nullable + ifs + loop + ifs + "far(x);\n",
		"function": "export function f(o: { a?: { b: number } } | undefined) {\n" + nullable + chains + loop + chains +
			"far(x);\n}\n",
	} {
		t.Run(name, func(t *testing.T) {
			nearFirst, farFirst := argumentTypes(t, source, "near", "far"), argumentTypes(t, source, "far", "near")
			if nearFirst["near"] != farFirst["near"] || nearFirst["far"] != farFirst["far"] {
				t.Errorf("near first gives %v, far first %v", nearFirst, farFirst)
			}
		})
	}
}

func TestAFunctionWithTooManyBranchesKeepsTypesThatDoNotDependOnFlow(t *testing.T) {
	source := "export function f(whole: { data: string }, either: string | number) {\nnear(whole); far(either);\n" +
		strings.Repeat("if (c) { g(); }\n", 1000) + "}\n"
	types := argumentTypes(t, source, "near", "far")
	if types["near"] != "{ data: string; }" || types["far"] != "any" {
		t.Errorf("got %v", types)
	}
}
