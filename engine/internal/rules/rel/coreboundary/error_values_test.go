package coreboundary

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func errorValueStatement(source string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/app.ts", Path: "/app.ts"}, source, core.ScriptKindTS)
	return file.Statements.Nodes[0]
}

func TestDroppedStackEvidence(t *testing.T) {
	const file = "worker.ts"
	const source = `declare function write(): Promise<void>;
declare const logger: { error(message: string): void };
export async function run() {
  try { await write() } catch (err) { logger.error(err.message) }
  try { await write() } catch (err) { logger.error(err.message); return }
  try { await write() } catch (err) { console.error(err.message) }
  try { await write(); throw new Error("invalid") } catch (err) { logger.error(err.message) }
  try { const later = async () => await write() } catch (err) { logger.error(err.message) }
  try { await write() } catch (err) { logger.error(err.message); await write() }
  try { await write() } catch (err) { logger.error(err.message) } finally { cleanup() }
  try { await write() } catch (err) { logger.error(err.stack) }
}`
	project := testprogram.New(t, map[string]string{file: source})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
	findings := CheckErrorValues(context, file, true, true)
	if len(findings) != 7 {
		t.Fatalf("got %d findings, want 7", len(findings))
	}
	for index, finding := range findings {
		confirmed := finding.String("confidence") == "confirmed" && finding.String("confidenceReason") == evidence.DroppedStack
		if finding.RuleID() != "error-logged-without-stack" || confirmed != (index < 3) {
			t.Errorf("line %d: %s confirmed = %t", finding.Line(), finding.RuleID(), confirmed)
		}
	}
}

func TestDroppedStackAfterConditionalRethrow(t *testing.T) {
	checkProofs(t, "error-logged-without-stack", evidence.DroppedStack, `declare function write(): Promise<void>;
declare const logger: { error(message: string): void };
declare const mode: { strict: string };
declare const fallback: Error;
export async function run(strict: boolean) {
  try { await write() } catch (err) { if (mode.strict === "yes") throw err; console.error("failed", err?.message) } // proven
  try { await write() } catch (err) { if (strict) { throw err } logger.error(err.message); return false } // proven
  try { await write() } catch (err) { if (!(err instanceof TypeError)) throw err; logger.error(err.message) }
  try { await write() } catch (err) { if (err.message !== "missing") throw err; logger.error(err.message) }
  try { await write() } catch (err) { if (strict) throw fallback; logger.error(err.message) }
  try { await write() } catch (err) { if (strict) throw err; else logger.error(err.message) }
  try { await write() } catch (err) { logger.error(err.message); if (strict) throw err }
  try { await write() } catch (err) { if (strict) throw err; logger.error(err.message); await write() }
  try { await write() } catch (err) { if (true) throw err; logger.error(err.message) }
  try { await write() } catch (err) { if (strict === strict) throw err; logger.error(err.message) }
}`, errorValues)
}

func TestDroppedStackAfterLastRetry(t *testing.T) {
	const setup = `declare function save(): Promise<void>;
declare function delay(value?: number): Promise<void>;
declare const cache: { set(): Promise<void> };
declare const limit: number;
export async function run() {
`
	const retry = `for (let pass = 0; pass < 4; pass++) { try { await save(); return } catch (err) { if (pass === 3) { console.error("failed", (err as Error)?.message); return } await delay() } }`
	var source strings.Builder
	source.WriteString(setup)
	source.WriteString(retry + " // proven\n")
	source.WriteString(`for (let round = 1; round <= 2; round++) { try { await save(); return } catch (err) { if (round === 2) { console.error(err.message); return } } } // proven
for (let round = 1; round <= 2; round++) { try { await save(); return } catch (round) { if (round === 2) { console.error(round.message); return } } }
`)
	for _, change := range []struct{ before, after string }{
		{"pass === 3", "pass === 1"},
		{"pass === 3", "pass === 4"},
		{"pass < 4", "pass < limit"},
		{"pass = 0", "pass = 3"},
		{"pass++", "pass += 2"},
		{"await delay()", "await delay(pass = 0)"},
		{"await save()", "await cache.set()"},
		{"await save(); return", "await save()"},
		{"(err as Error)?.message", "err"},
		{"; return } await", "; await save(); return } await"},
		{"; return } await", "; throw err } await"},
		{"await delay() }", "await delay() } finally { cleanup() }"},
	} {
		source.WriteString(strings.Replace(retry, change.before, change.after, 1) + "\n")
	}
	source.WriteString("}")
	checkProofs(t, "error-logged-without-stack", evidence.DroppedStack, source.String(), errorValues)
	checkFileProofs(t, "scripts/job.ts", "error-logged-without-stack", evidence.DroppedStack, setup+retry+"\n}", errorValues)
}

func TestDroppedStackAfterAwaitedReplacement(t *testing.T) {
	checkProofs(t, "error-logged-without-stack", evidence.DroppedStack, `declare function read(): Promise<string>;
declare function recover(): Promise<string>;
declare const cache: { get(): Promise<string> };
declare const logger: { error(message: string): void; warn(message: string): void };
export async function load(enabled: boolean) {
  let value: string, other: string;
  try { try { value = await read() } catch { value = await recover() } } catch (err) { logger.error(err.message) } // proven
  try {
    try { value = await read() } catch (err) {
      logger.error(err.message);
      logger.warn("Trying another source");
      value = await recover();
    }
    return value;
  } catch (err) { logger.error(err.message); return "" } // proven
  try { try { value = await read() } catch { value = "" } } catch (err) { logger.error(err.message) }
  try { try { value = await read() } catch { other = await recover() } } catch (err) { logger.error(err.message) }
  try { try { value = await read() } catch (value) { value = await recover() } } catch (err) { logger.error(err.message) }
  try { try { value = await read() } catch { value = await cache.get() } } catch (err) { logger.error(err.message) }
  try { try { value = await read() } catch { value = await recover() } finally { return } } catch (err) { logger.error(err.message) }
  try { try { value = await read() } catch { if (!enabled) return; value = await recover() } } catch (err) { logger.error(err.message) }
  try { try { value = await read() } catch { process.exit(1); value = await recover() } } catch (err) { logger.error(err.message) }
  try { try { value = await read() } catch { value = await recover() } throw new Error("invalid") } catch (err) { logger.error(err.message) }
}`, errorValues)
}

func TestDiscardedCauseEvidence(t *testing.T) {
	const file = "reader.ts"
	const source = `declare function read(): Promise<string>;
export async function run(input: string, options: ErrorOptions) {
  try { return await read() } catch (err) { throw new Error("read failed") }
  try { return JSON.parse(input) } catch (err) { throw new Error("parse failed") }
  try { await read() } catch (err) { throw new Error("validation failed") }
  try { const later = () => JSON.parse(input) } catch (err) { throw new Error("setup failed") }
  try { return await read() } catch (err) { throw new Error("read failed", options) }
  try { return await read() } catch (err) { throw new Error("read failed", { cause: err }) }
}
export function shadow(JSON: { parse(text: string): string }, input: string) {
  try { return JSON.parse(input) } catch (err) { throw new Error("unknown parser") }
}`
	project := testprogram.New(t, map[string]string{file: source})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
	findings := CheckErrorValues(context, file, true, true)
	if len(findings) != 6 {
		t.Fatalf("got %d findings, want 6", len(findings))
	}
	for index, finding := range findings {
		confirmed := finding.String("confidence") == "confirmed" && finding.String("confidenceReason") == evidence.DiscardedCause
		if finding.RuleID() != "error-rethrown-without-cause" || confirmed != (index < 2) {
			t.Errorf("line %d: %s confirmed = %t", finding.Line(), finding.RuleID(), confirmed)
		}
	}
}

func TestCallableErrorDiscardedCause(t *testing.T) {
	const file = "reader.ts"
	const source = `declare function read(): Promise<string>;
export async function load() {
  try { return await read() } catch (err) { throw Error("failed") }
  try { return await read() } catch (err) { throw new Error("failed") }
  try { return await read() } catch (err) { throw globalThis.Error("failed") }
  try { return await read() } catch (err) { throw Error("failed", { cause: err }) }
}
export async function local(Error: ErrorConstructor) {
  Error = TypeError;
  try { return await read() } catch (err) { throw Error("failed") }
}
`
	for _, sample := range []struct {
		prefix string
		want   int
	}{
		{"", 3},
		{"Error = TypeError;", 0},
		{"globalThis['Error'] = TypeError;", 0},
	} {
		project := testprogram.New(t, map[string]string{file: sample.prefix + source})
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
		findings := CheckErrorValues(context, file, true, true)
		if len(findings) != sample.want {
			t.Errorf("prefix %q: got %d findings, want %d", sample.prefix, len(findings), sample.want)
		}
		for index, finding := range findings {
			if finding.Line() != index+3 || finding.RuleID() != "error-rethrown-without-cause" ||
				finding.String("confidence") != "confirmed" || finding.String("confidenceReason") != evidence.DiscardedCause {
				t.Errorf("prefix %q: unexpected finding at line %d: %s", sample.prefix, finding.Line(), finding.RuleID())
			}
		}
	}
}

func TestRepeatedPublicErrorMessageStaysContextual(t *testing.T) {
	const file = "connect.ts"
	const source = `declare function read(): Promise<string>;
export async function connect() {
  try { if (!await read()) throw Error('unavailable') } catch (err) { throw new Error("unavailable") }
  try { if (!await read()) throw new Error('unavailable') } catch (err) { throw Error("unavailable") }
  try { const response = await read(); if (!response.length) { throw Error('unavailable') } } catch (err) { throw Error("unavailable") }
  try { if (!configured) throw Error('unavailable'); return JSON.parse(raw) } catch (err) { throw Error("unavailable") }
  try { if (!await read()) throw Error('empty') } catch (err) { throw Error("unavailable") }
  try { const later = () => { throw Error('unavailable') }; return await read() } catch (err) { throw Error("unavailable") }
}`
	project := testprogram.New(t, map[string]string{file: source})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
	findings := CheckErrorValues(context, file, true, true)
	if len(findings) != 6 {
		t.Fatalf("got %d review findings, want 6", len(findings))
	}
	for index, finding := range findings {
		if finding.RuleID() != "error-rethrown-without-cause" || (finding.String("confidence") == "confirmed") != (index >= 3) {
			t.Errorf("unexpected discarded cause evidence on line %d", finding.Line())
		}
	}
}

func TestGlobalErrorWriteOrder(t *testing.T) {
	const file = "reader.ts"
	const attempt = `try { JSON.parse(input) } catch (err) { throw new Error("failed") }`
	const prefix = "export {}; declare const input: string;\n"
	for _, sample := range []struct {
		name, source string
		want         int
	}{
		{"between top-level catches", attempt + "\nError = TypeError;\n" + attempt, 1},
		{"later global property", attempt + " globalThis['Error'] = TypeError;", 1},
		{"callback", "const later = () => { " + attempt + " }; Error = TypeError; later();", 0},
		{"loop", "for (const item of [1, 2]) { " + attempt + " Error = TypeError; }", 0},
		{"hoisted writer", "replace(); " + attempt + " Error = TypeError; function replace() { Error = RangeError; }", 0},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{file: prefix + sample.source})
			context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
			findings := CheckErrorValues(context, file, true, true)
			if len(findings) != sample.want {
				t.Fatalf("got %d findings, want %d", len(findings), sample.want)
			}
			for _, finding := range findings {
				if finding.Line() != 2 || finding.RuleID() != "error-rethrown-without-cause" || finding.String("confidence") != "confirmed" {
					t.Errorf("expected confirmed discarded cause, got %s", finding.RuleID())
				}
			}
		})
	}
}

func TestErrorValuesBuiltInsAndCausePositions(t *testing.T) {
	for _, test := range []struct {
		source, name string
		cause        bool
	}{
		{"Error('bad')", "Error", false},
		{"new globalThis['TypeError']('bad', {['cause']: e})", "TypeError", true},
		{"new Error('bad', {...opts})", "Error", false},
		{"new Error('bad', {}, ...later)", "Error", false},
		{"AggregateError([], {cause: e})", "AggregateError", false},
		{"new AggregateError([], 'bad', {cause: e})", "AggregateError", true},
		{"new AggregateError(...args)", "AggregateError", true},
		{"new domain.Error()", "", false},
		{"new AppError()", "", false},
	} {
		expression := errorValueStatement("throw " + test.source).Expression()
		name := builtInErrorConstructed(expression, nil)
		cause := mayCarryCause(expression, name)
		if name != test.name || cause != test.cause {
			t.Errorf("%s: got %q, %t; want %q, %t", test.source, name, cause, test.name, test.cause)
		}
	}
}

func TestErrorValuesNonZeroAndThrowKinds(t *testing.T) {
	for _, test := range []struct {
		source, kind string
		nonZero      bool
	}{
		{"-0", "a number", false},
		{"+(1_000)", "a number", true},
		{"0x10", "a number", true},
		{"-0.5", "a number", true},
		{"1n", "a bigint", false},
		{"-1n", "a bigint", false},
		{"~1n", "a bigint", false},
		{"+1n", "", false},
		{"+true", "a number", false},
		{"-'1'", "a number", false},
		{"~false", "a number", false},
		{"-unknown", "", false},
		{"typeof problem", "a string", false},
		{"flag ? 'timeout' : 'cancelled'", "a string", false},
		{"flag ? 'timeout' : new Error()", "", false},
		{"flag ? new Error() : 'cancelled'", "", false},
		{"flag ? 3 : 'cancelled'", "", false},
		{"!1", "a boolean", false},
		{"!error", "a boolean", false},
		{"void 0", "undefined", false},
		{"(-(-1))", "a number", false},
		{"1 + 2", "", false},
		{"1 + ('value' + code)", "a string", false},
		{"undefined", "undefined", false},
		{"false", "a boolean", false},
		{"null", "null", false},
		{"[]", "an array", false},
	} {
		expression := errorValueStatement("throw " + test.source).Expression()
		kind, nonZero := nonErrorValueKind(expression, nil), isNonZeroLiteral(expression)
		if kind != test.kind || nonZero != test.nonZero {
			t.Errorf("%s: got %q, %t; want %q, %t", test.source, kind, nonZero, test.kind, test.nonZero)
		}
	}
}

func TestComputedNonErrorThrowsDoNotOfferStringEdits(t *testing.T) {
	const file = "failure.ts"
	project := testprogram.New(t, map[string]string{file: `export function fail(flag: boolean) {
  if (flag) throw typeof flag;
  throw flag ? "timeout" : "cancelled";
}`})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
	findings := CheckErrorValues(context, file, true, true)
	if len(findings) != 2 {
		t.Fatalf("got %d findings, want two computed string throws", len(findings))
	}
	for _, finding := range findings {
		if finding.String("ruleId") != "throw-non-error" || finding.Plans != nil {
			t.Errorf("line %d: want a throw-non-error diagnostic without a fix", finding.Line())
		}
	}
}

func TestErrorValuesInterpolatedStack(t *testing.T) {
	for _, test := range []struct {
		args string
		want bool
	}{
		{"'%% %d %s', 1, err.stack", true},
		{"'%d %s', err.stack", false},
		{"'%s', {stack: err.stack}", false},
		{"'%o', {stack: err.stack, stack: 'lost'}", false},
		{"'%j', {stack: 'lost', stack: [err['stack']]}", true},
		{"'%O', [[[[[[err.stack]]]]]]", true},
		{"'%O', [[[[[[[err.stack]]]]]]]", false},
		{"`failed: ${err.stack}`", true},
		{"`failed: ${0}%s`, err.stack", true},
		{"'%s', other.stack", false},
		{"'%x %s', err.stack", true},
	} {
		clause := errorValueStatement("try {} catch (err) { logger.error(" + test.args + ") }").AsTryStatement().CatchClause
		call := tsx.Statements(clause.AsCatchClause().Block)[0].Expression()
		search := stackSearchContext{caught: caughtError(clause, nil), clause: clause}
		if got := hasInterpolatedStack(tsx.Arguments(call), search); got != test.want {
			t.Errorf("logger.error(%s): got %t, want %t", test.args, got, test.want)
		}
	}
}

func TestErrorValuesFallbackShadowing(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"catch { return 0 }", true},
		{"catch (err) { try {} catch (err) { log(err) } return 0 }", true},
		{"catch (err) { return other.err }", true},
		{"catch (err) { log(err); return 0 }", false},
		{"catch ({message}) { return 0 }", false},
		{"catch (err) { return 0; clean() }", false},
	} {
		trial := errorValueStatement("try { throw 1 } " + test.source).AsTryStatement()
		thrown := tsx.Statements(trial.TryBlock)[0]
		cache := map[*ast.Node]bool{}
		if got := returnsLocalFallback(thrown, nil, cache); got != test.want || len(cache) != 1 || cache[trial.CatchClause] != test.want {
			t.Errorf("%s: got %t, want %t, cache %v", test.source, got, test.want, cache)
		}
	}
}

func TestThrowStringPlanObjectKeys(t *testing.T) {
	plan := throwStringPlanObject(&coreresource2.ThrowStringPlanValue{
		Source:   coreresource2.ThrowStringSource{Text: "throw 'x'", FileName: "/app.ts"},
		Snapshot: model.FixSourceSnapshot{Hash: "abc", Membership: &model.FixSourceMembership{Root: "/", Hash: "def"}},
		Edit:     model.TextEdit{Start: 6, End: 9, Text: "new Error('x')"},
	})
	encoded, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"source":{"text":"throw 'x'","fileName":"/app.ts"},"snapshot":{"files":[],"hash":"abc","membership":{"root":"/","hash":"def"}},"edit":{"start":6,"end":9,"text":"new Error('x')"}}`
	if string(encoded) != want {
		t.Errorf("got %s, want %s", encoded, want)
	}
}
