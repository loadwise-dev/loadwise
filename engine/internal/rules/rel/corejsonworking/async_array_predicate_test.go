package corejsonworking

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestAsyncFilterProof(t *testing.T) {
	const source = `const keep = async (item: number) => item > 0;
async function group(input: Promise<number>[]) {
  const items = await Promise.all(input);
  return items.filter(keep).filter(item => item !== 1);
}
const rows = [0, 1];
const inline = [0, 1]["filter"](async value => value > 0);
function shadowed(keep: (item: number) => boolean) { return [1].filter(keep) }
declare const opaque: (item: number) => Promise<boolean>;
const typed = [1].filter(opaque);
const some = [1].some(keep);
rows.filter(keep);
const iterator = [1].filter(async function* () { yield true });
declare const custom: { filter: Array<number>["filter"] };
const borrowed = custom.filter(keep);
const changed = [1];
const alias = changed;
alias.filter = custom.filter;
const overwritten = changed.filter(keep);
const defined = [2];
Object.defineProperty(defined, "filter", { value: custom.filter });
const patched = defined.filter(keep);
const proxy = new Proxy([1], { get() { return () => [] } });
const intercepted = proxy.filter(keep);
class Custom extends Array<number> { filter: Array<number>["filter"] = () => [] }
const widened: number[] = new Custom();
const overridden = widened.filter(keep);
const delegated = [1];
Object.assign(delegated, custom);
const reassigned = delegated.filter(keep);`
	for _, proofOnly := range []bool{false, true} {
		project := testprogram.New(t, map[string]string{"service.ts": source})
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "service.ts"), "rel")
		context.Scan.ProofOnlyRules = map[string]bool{asyncArrayPredicateRule: proofOnly}
		var confirmed, review []int
		for _, finding := range CheckPromiseUsage(context, "service.ts", true) {
			if finding.String("confidence") == "confirmed" && finding.String("confidenceReason") == evidence.TruthyFilter {
				confirmed = append(confirmed, finding.Line())
			} else {
				review = append(review, finding.Line())
			}
		}
		wantReview := []int{10, 11, 12, 22, 24, 27, 30}
		if proofOnly {
			wantReview = nil
		}
		if !slices.Equal(confirmed, []int{4, 7}) || !slices.Equal(review, wantReview) {
			t.Errorf("proofOnly=%t confirmed %v, review %v", proofOnly, confirmed, review)
		}
	}
}

func TestAsyncFilterBuiltInOverride(t *testing.T) {
	const source = `
async function run(items: Promise<number>[]) {
  const rows = await Promise.all(items);
  return rows.filter(async value => value > 0);
}`
	for _, setup := range []string{
		"Array.prototype.filter = replacement;",
		"Object.assign(Array.prototype, replacement);",
		"Promise.all = replacement;",
		"declare const Promise: PromiseConstructor;",
	} {
		project := testprogram.New(t, map[string]string{"service.ts": "export {}; " + setup + source})
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "service.ts"), "rel")
		context.Scan.ProofOnlyRules = map[string]bool{asyncArrayPredicateRule: true}
		if findings := CheckPromiseUsage(context, "service.ts", true); len(findings) > 0 {
			t.Errorf("confirmed an overridden built-in after %s", setup)
		}
	}
}

func TestAsyncArrayPredicateErasedReturn(t *testing.T) {
	const file = "predicates.ts"
	const source = `type Observer = (value: number) => void;
const values = [0, 1];
const keep: Observer = async value => value > 0;
const hidden: (value: number) => unknown = async function (value) { return value > 0 };
const loose: (value: number) => any = async value => value > 0;
values.filter(keep);
values.some(hidden);
values.every(loose);
values.filter(async value => value > 0);
const sync: Observer = value => value > 0;
values.filter(sync);
function opaque(keep: Observer) { values.filter(keep) }
let mutable: Observer = async value => value > 0;
mutable = sync;
values.filter(mutable);
const generator: Observer = async function* (value) { yield value };
values.filter(generator);
const overloaded: { (n: number): void; (n: string): void } = async () => true;
values.filter(overloaded);
declare const custom: { filter: Array<number>["filter"] };
custom.filter(keep);
const replaced = [1, 2];
declare const otherFilter: Array<number>["filter"];
replaced.filter = otherFilter;
replaced.filter(keep);`
	for _, strict := range []bool{false, true} {
		project := testprogram.New(t, map[string]string{file: source}, func(options *core.CompilerOptions) {
			if !strict {
				options.StrictNullChecks = core.TSFalse
			}
		})
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
		var lines []int
		for _, finding := range CheckPromiseUsage(context, file, strict) {
			if finding.RuleID() == asyncArrayPredicateRule {
				lines = append(lines, finding.Line())
			}
		}
		if want := []int{6, 7, 8, 9}; !slices.Equal(lines, want) {
			t.Errorf("strictNullChecks=%t got lines %v, want %v", strict, lines, want)
		}
	}
}
