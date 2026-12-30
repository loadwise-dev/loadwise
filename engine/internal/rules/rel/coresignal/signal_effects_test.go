package coresignal

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestEffectFrameworkGuard(t *testing.T) {
	for _, text := range []string{
		"", "watch", "watcherEffect", "watchEffect", "watchPostEffect", "watchSyncEffect", "WATCH",
		"solid-js", "@angular/core", "vue", "#imports", "#app", "$effect", "évue", "\xff#app",
	} {
		if got, want := hasEffectFrameworkMarker(text), frameworkMarkers.Test(text); got != want {
			t.Errorf("hasEffectFrameworkMarker(%q) = %v, want %v", text, got, want)
		}
	}
}

func parseEffectExpression(text string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/effects.ts", Path: "/effects.ts"}, "("+text+");", core.ScriptKindTS)
	return tsx.SkipParentheses(file.Statements.Nodes[0].Expression())
}

func TestSolidInitialValues(t *testing.T) {
	for _, example := range []struct {
		source string
		want   bool
	}{
		{"undefined", true}, {"-1", true}, {"!1", true}, {"null", true}, {"`initial`", true},
		{"{name: 'x', 2: true}", true}, {"{effect: run}", false}, {"{'error': handle}", false},
		{"{...options}", false}, {"{[name]: true}", false}, {"initial", false}, {"() => 0", false},
	} {
		if got := isInitialValue(parseEffectExpression(example.source)); got != example.want {
			t.Errorf("isInitialValue(%s) = %v, want %v", example.source, got, example.want)
		}
	}
}

func TestEffectCallOrder(t *testing.T) {
	callback := parseEffectExpression("() => { first(); const a = second(), b = (third()); if (ok) conditional(); return fourth(); }")
	var got []string
	for _, call := range unconditionalCalls(callback) {
		got = append(got, tsx.Text(ast.GetSourceFileOfNode(call), call))
	}
	if want := []string{"first()", "second()", "third()", "fourth()"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestEffectAliasDepth(t *testing.T) {
	followed := make(map[*ast.Node]int)
	declaration := parseEffectExpression("previous")
	for _, example := range []struct {
		depth int
		want  bool
	}{{3, true}, {3, false}, {2, true}, {3, false}, {1, true}, {2, false}} {
		if got := isFirstFollow(declaration, example.depth, followed); got != example.want {
			t.Fatalf("depth %d returned %v, want %v", example.depth, got, example.want)
		}
	}
}

func TestMemoArithmeticChanges(t *testing.T) {
	for _, example := range []struct {
		operator   ast.Kind
		literal    string
		left, want bool
	}{
		{ast.KindPlusToken, "0", false, true},
		{ast.KindMinusToken, "1e999", true, false},
		{ast.KindAsteriskToken, "0x10", true, true},
		{ast.KindAsteriskToken, "0", false, false},
		{ast.KindSlashToken, "2", true, false},
		{ast.KindSlashToken, "2", false, true},
		{ast.KindSlashToken, "0", false, false},
		{ast.KindPercentToken, "4", false, false},
	} {
		if got := memoArithmeticChanges(example.operator, example.literal, example.left); got != example.want {
			t.Errorf("memoArithmeticChanges(%v, %q, %v) = %v, want %v", example.operator, example.literal, example.left, got, example.want)
		}
	}
}

func signalTestContext(t *testing.T, filename, source string) *rule.Context {
	t.Helper()
	files := vfstest.FromMap(map[string]string{filename: source}, true)
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{filename}, tspath.ComparePathsOptions{CurrentDirectory: "/"}),
		Host:           compiler.NewCompilerHost("/", files, "/", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	scan := &rule.Scan{CurrentDirectory: "/", FS: files}
	analysis := &rule.Program{Scan: scan, TS: program, Checker: typeChecker, FS: files, Options: program.Options()}
	t.Cleanup(analysis.Track())
	return rule.NewContext(scan, analysis, program.GetSourceFile(filename), "reliability")
}

func TestSignalEffectsInSourceOrder(t *testing.T) {
	const filename = "/effects.svelte.ts"
	const source = `import { createEffect, createSignal } from "solid-js";
import { effect, signal } from "@angular/core";
import { watchPostEffect, ref } from "vue";
const [count, setCount] = createSignal(0);
const total = signal(0), item = ref(0), state = $state(0);
createEffect(async () => { count(); await work(); count(); });
createEffect(async () => { await work(); count(); });
createEffect(() => { count(); setCount(0); });
createEffect(() => { const current = count(); setCount(current + 1); });
effect(async () => { await work(); total(); });
watchPostEffect(async () => { await work(); item.value; });
$effect.pre(async () => { await work(); state; });
function unstable() { setCount(count() + 1); }
unstable = other;
createEffect(unstable);
createEffect(() => { count(); if (ready) return; setCount(previous => previous + 1); });
`
	context := signalTestContext(t, filename, source)
	type location struct {
		ruleID string
		line   int
		column int
	}
	var got []location
	for _, finding := range CheckSignalEffects(context, filename) {
		got = append(got, location{finding.RuleID(), finding.Line(), finding.Column()})
	}
	want := []location{
		{"solid-async-effect-callback", 7, 42},
		{"solid-effect-writes-read-signal", 9, 47},
		{"angular-async-effect-callback", 10, 36},
		{"vue-async-effect-callback", 11, 45},
		{"svelte-async-effect-callback", 12, 41},
	}
	if !slices.Equal(got, want) {
		t.Errorf("signal effects = %v, want %v", got, want)
	}
}

func TestEffectsRunOnlyActiveCallbackBindings(t *testing.T) {
	const filename = "/effects.ts"
	context := signalTestContext(t, filename, `import { createEffect, createSignal } from "solid-js";
const [count, setCount] = createSignal(0);
const sync = async () => { await work(); count() };
const first = sync, second = first;
createEffect(second);
function bump() { setCount(count() + 1) }
const update = bump;
createEffect(update);
function* dormant() { setCount(count() + 1) }
createEffect(dormant);
createEffect(async function* () { await work(); count() });
function shadow(second: () => void) { createEffect(second) }
function replaced() { setCount(count() + 1) }
replaced = other;
const alias = replaced;
createEffect(alias);
const cycle = cycle;
createEffect(cycle);
`)
	var lines []int
	for _, finding := range CheckSignalEffects(context, filename) {
		lines = append(lines, finding.Line())
	}
	if want := []int{3, 6}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}
