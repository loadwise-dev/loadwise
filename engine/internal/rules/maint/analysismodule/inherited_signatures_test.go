package analysismodule

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/quality"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestParameterLimitsApplyToContractSignatures(t *testing.T) {
	const signature = "list(page: number, limit: number, offset: number, sort: string, order: string, search: string, filter: string)"
	text := `import { computed } from "nanostores"
interface Pages { read(page: number, limit: number, offset: number): void }
class Reader implements Pages { read(page: number, limit: number, offset: number) {} }
const view = computed([pages, limits, offsets], (page, limit, offset) => page)
interface Reports { ` + signature + `: void }
class Reporter implements Reports { ` + signature + ` {} }
const summary = computed([pages, limits, offsets, sorts, orders, searches, filters],
  (page, limit, offset, sort, order, search, filter) => page)`
	files := vfstest.FromMap(map[string]string{"/app/package.json": "{}", "/app/view.ts": text}, true)
	input := SourceInput{Root: "/app", File: "view.ts", Text: &text}
	resolver := maintinputs.CreateResolver(files, input.Root, []string{input.File}, nil, nil)
	for _, test := range []struct {
		limit, count int
		contextual   bool
	}{{2, 4, false}, {3, 2, false}, {5, 2, true}, {6, 2, false}, {7, 0, false}} {
		limits := model.AnalysisLimits{SizeLimits: quality.DefaultLimits}
		limits.LongParameterCount = test.limit
		_, result := AnalyzeSource(files, input, resolver, model.AnalysisOptions{Limits: &limits})
		count := 0
		for _, finding := range result.Findings {
			if finding.RuleID() == "long-parameter-list" {
				count++
				if (finding.String("contextualReason") != "") != test.contextual {
					t.Errorf("limit %d, line %d: want contextual %t", test.limit, finding.Line(), test.contextual)
				}
			}
		}
		if count != test.count {
			t.Errorf("limit %d: got %d reports, want %d", test.limit, count, test.count)
		}
	}
}

func TestInheritedParametersFollowResolvedBaseAcrossCacheHits(t *testing.T) {
	const parameters = "scope: string, from: number, count: number, ids: string[], kind: number | string, label?: string"
	const contract = "export abstract class Pager<T> { abstract read(" + parameters + "): T; abstract list(" + parameters + "): T }"
	text := "import { Pager as Parent } from './base';\n" +
		"class Reader extends Parent<number> {\n" +
		"  read(" + strings.Replace(parameters, "label", "_label", 1) + ") { return 1 }\n" +
		"  list(" + parameters + ") { return 2 }\n" +
		"  extra(" + parameters + ") { return 3 }\n}"
	input := SourceInput{Root: "/app", File: "src/reader.ts", Text: &text}
	environment := "same"
	options := model.AnalysisOptions{CacheEnvironment: &environment}
	for _, base := range []string{contract, "export abstract class Pager<T> {}", contract} {
		files := vfstest.FromMap(map[string]string{
			"/app/package.json":  "{}",
			"/app/src/base.ts":   base,
			"/app/src/reader.ts": text,
		}, true)
		resolver := maintinputs.CreateResolver(files, input.Root, []string{input.File, "src/base.ts"}, nil, nil)
		baseParses := 0
		options.ParseFile = func(file, source string) *ast.SourceFile {
			if file == "/app/src/base.ts" {
				baseParses++
			}
			return createSourceFile(file, source)
		}
		_, result := AnalyzeSource(files, input, resolver, options)
		if result == nil || (result.FreshFacts == nil) != (options.CachedFacts != nil) {
			t.Fatal("expected fresh facts on the first pass only")
		}
		if result.FreshFacts != nil {
			options.CachedFacts = result.FreshFacts
		}
		count := 0
		for _, finding := range result.Findings {
			if finding.RuleID() != "long-parameter-list" {
				continue
			}
			count++
			wantContext := base == contract && (finding.Line() == 3 || finding.Line() == 4)
			if reason := finding.String("contextualReason"); (reason != "") != wantContext {
				t.Errorf("line %d with contract %t: got reason %q", finding.Line(), base == contract, reason)
			}
		}
		if count != 3 || baseParses != 1 {
			t.Errorf("got %d findings and %d base parses, want three findings and one parse", count, baseParses)
		}
	}
}

func TestInheritedParametersRequireDirectResolvedContract(t *testing.T) {
	const method = "lookup(key: string, names: string[], start: number, end: number, active: boolean, labels?: string[])"
	const exported = "export interface Store { " + method + ": void }"
	for _, test := range []struct {
		name    string
		base    string
		context bool
	}{
		{"aliased interface", exported, true},
		{"not exported", strings.TrimPrefix(exported, "export "), false},
		{"default export", strings.Replace(exported, "export", "export default", 1), false},
		{"broken base", exported + " const invalid = ;", false},
		{"unrelated export", strings.Replace(exported, "Store", "Other", 1), false},
		{"oversize base", exported + strings.Repeat(" ", 300*1024), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			text := "import type { Store } from '@/base'; class Cache implements Store { " + method + " {} }"
			files := vfstest.FromMap(map[string]string{
				"/app/package.json":  "{}",
				"/app/tsconfig.json": `{"compilerOptions":{"baseUrl":".","paths":{"@/*":["src/*"]}}}`,
				"/app/src/base.ts":   test.base,
				"/app/src/cache.ts":  text,
			}, true)
			input := SourceInput{Root: "/app", File: "src/cache.ts", Text: &text}
			resolver := maintinputs.CreateResolver(files, input.Root, []string{input.File, "src/base.ts"}, nil, nil)
			_, result := AnalyzeSource(files, input, resolver, model.AnalysisOptions{})
			for _, finding := range result.Findings {
				if finding.RuleID() == "long-parameter-list" {
					if reason := finding.String("contextualReason"); (reason != "") != test.context {
						t.Errorf("unexpected contextual reason %q", reason)
					}
					return
				}
			}
			t.Fatal("missing parameter list finding")
		})
	}
}
