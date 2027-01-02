package collectionscollection

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestRecursiveObjectCopies(t *testing.T) {
	const entries = `export const clean = (input: string | object): unknown => {
		if (typeof input !== 'object') return input;
		return Object.entries(input).reduce((acc, [key, value]) => {
			const next = clean(value);
			return {...acc, [key]: next};
		}, {});
	}`
	const keys = `export const clean = (input: unknown, depth = 0): unknown => {
		const obj = input as Record<string, unknown>;
		const keys = Object.keys(obj);
		return keys.reduce((acc, key) => ({...acc, [key]: clean(obj[key], depth + 1)}), {});
	}`
	const conditional = `export const clean = <T>(input: T): unknown => {
		return Object.entries(input as Record<string, unknown>).reduce((acc, [key, value]) => {
			if (value === undefined) return acc;
			if (typeof value !== 'object') return {...acc, [key]: value};
			const next = clean(value);
			return next ? {...acc, [key]: next} : acc;
		}, {});
	}`
	samples := []struct {
		file, source string
		confirmed    bool
	}{
		{"entries.ts", entries, true},
		{"keys.ts", keys, true},
		{"restEntry.ts", strings.Replace(entries, "[key, value]", "...[key, value]", 1), false},
		{"restKeys.ts", strings.Replace(keys, "(acc, key)", "(acc, ...key)", 1), false},
		{"conditional.ts", conditional, true},
		{"width.ts", strings.Replace(entries, "return Object", "if (Object.keys(input).length > 2) return input; return Object", 1), false},
		{"aliasWidth.ts", strings.Replace(keys, "return keys", "if (keys.length > 2) return input; return keys", 1), false},
		{"depth.ts", strings.Replace(keys, "return keys", "if (depth > 2) return input; return keys", 1), true},
		{"otherWidth.ts", strings.Replace(entries, "return Object", "if (Object.keys({other: 1}).length > 2) return input; return Object", 1), true},
		{"schema.ts", strings.Replace(entries, "clean(value)", "clean({properties: value})", 1), false},
		{"helper.ts", strings.Replace(entries, "clean(value)", "String(value)", 1), false},
		{"bounded.ts", strings.Replace(entries, "string | object", "{ name: string }", 1), false},
		{"constrained.ts", strings.Replace(conditional, "<T>", "<T extends { name: string }>", 1), false},
		{"swapped.ts", strings.Replace(entries, "clean(value)", "clean(key)", 1), false},
		{"guard.ts", strings.Replace(entries, "const next", "if (key !== 'name') return acc; const next", 1), false},
		{"counter.ts", "let seen = 0; " + strings.Replace(entries, "const next", "if (++seen > 1) return acc; const next", 1), false},
		{"counterField.ts", "const state = {seen: 0}; " + strings.Replace(entries, "const next", "if (state.seen++ > 0) return acc; const next", 1), false},
		{"child.ts", strings.Replace(entries, "const next", "value = {}; const next", 1), false},
		{"reassigned.ts", strings.Replace(entries, "return Object", "input = {name:'small'}; return Object", 1), false},
		{"shadowed.ts", strings.Replace(entries, "const next", "const clean = String; const next", 1), false},
		{"reset.ts", strings.Replace(conditional, "return acc;", "return {};", 1), false},
		{"wrongKey.ts", strings.Replace(keys, "obj[key]", "obj['name']", 1), false},
		{"capped.ts", strings.Replace(keys, "Object.keys(obj)", "Object.keys(obj).slice(0, 3)", 1), false},
		{"seed.ts", strings.Replace(entries, "}, {});", "}, {existing: true});", 1), false},
	}
	files := make(map[string]string)
	for _, sample := range samples {
		files[sample.file] = sample.source
	}
	project := testprogram.New(t, files)
	for _, sample := range samples {
		file := project.File(t, sample.file)
		for _, proofOnly := range []bool{false, true} {
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			context.Scan.ProofOnlyRules = map[string]bool{reduceRuleID: proofOnly}
			confirmed := 0
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				if report.RuleID == reduceRuleID && report.Details != nil && report.Details.String("confidenceReason") == evidence.CopiedPrefix {
					confirmed++
				} else if proofOnly {
					t.Errorf("%s: unexpected report without proof", sample.file)
				}
			}
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) {
					checkCollectionCall(context, node)
				}
			})
			if (confirmed == 1) != sample.confirmed {
				t.Errorf("%s proofOnly=%t: got %d confirmations, want confirmed=%t", sample.file, proofOnly, confirmed, sample.confirmed)
			}
		}
	}
}
