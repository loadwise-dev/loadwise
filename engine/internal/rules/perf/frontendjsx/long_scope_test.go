package frontendjsx

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// cleanupReports runs a call rule and a class rule over one file and lists the reported lines.
func cleanupReports(t *testing.T, source string, check func(node *ast.Node, context *rule.Context)) []int {
	t.Helper()
	project := testprogram.New(t, map[string]string{"component.ts": source}, func(options *core.CompilerOptions) {
		options.Lib = []string{"lib.es2022.d.ts", "lib.dom.d.ts"}
	})
	file := project.File(t, "component.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
	var lines []int
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		lines = append(lines, 1+strings.Count(source[:tsx.Start(file, report.Node)], "\n"))
	}
	jsretest.FinishesSoon(t, func() {
		for _, node := range tsx.Preorder(file) {
			check(node, context)
		}
	})
	return lines
}

func checkVueMount(node *ast.Node, context *rule.Context) {
	if ast.IsCallExpression(node) {
		CheckVueMounted(node, context)
	}
}

func checkMount(node *ast.Node, context *rule.Context) {
	if ast.IsCallExpression(node) {
		CheckMountHookCleanup(node, context)
	}
}

func checkAngular(node *ast.Node, context *rule.Context) {
	if ast.IsClassDeclaration(node) {
		CheckAngularLifecycleCleanup(node, context)
	}
}

func TestVueMountsSharingOneScope(t *testing.T) {
	lines := cleanupReports(t, `import { onMounted, onUnmounted } from "vue";
declare const tick: () => void;
export function first() {
	let cleared: any, kept: any, inner: any, swapped: any;
	onMounted(() => { cleared = setInterval(tick, 1000); });
	onMounted(() => { kept = setInterval(tick, 1000); });
	onMounted(() => { inner = setInterval(tick, 1000); clearInterval(inner); });
	onMounted(() => { window.addEventListener("resize", tick); });
	onMounted(() => { window.addEventListener("scroll", tick); });
	onMounted(() => { swapped = setInterval(tick, 1000); swapped = setInterval(tick, 2000); });
	onUnmounted(() => { clearInterval(cleared); clearInterval(swapped); });
	onUnmounted(() => window.removeEventListener("resize", tick));
}
export function second() {
	let cleared: any;
	onMounted(() => { cleared = setInterval(tick, 1000); });
}
`, checkVueMount)
	if want := []int{6, 9, 10, 16}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}

func TestMountHandlesSharingOneFile(t *testing.T) {
	lines := cleanupReports(t, `import { createEffect, onCleanup } from "solid-js";
declare const tick: () => void, element: Element;
export function first() {
	createEffect(() => { const timer = setInterval(tick, 1000); });
	createEffect(() => { const timer = setInterval(tick, 1000); onCleanup(() => clearInterval(timer)); });
	createEffect(() => { const watcher = new ResizeObserver(tick); watcher.observe(element); });
	createEffect(() => { const watcher = new ResizeObserver(tick); watcher.observe(element); onCleanup(() => watcher.unobserve(element)); });
	createEffect(() => { window.addEventListener("resize", tick); });
	createEffect(() => { window.addEventListener("scroll", tick); });
	onCleanup(() => window.removeEventListener("scroll", tick));
}
`, checkMount)
	if want := []int{4, 6}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}

func TestClassFieldsSharingOneClass(t *testing.T) {
	lines := cleanupReports(t, `declare const tick: () => void;
class Clock {
	kept: any; cleared: any; bracketed: any;
	ngOnInit() {
		this.kept = setInterval(tick, 1000);
		this.cleared = setInterval(tick, 1000);
		this.bracketed = setInterval(tick, 1000);
		window.addEventListener("resize", tick);
	}
	ngOnDestroy() { clearInterval(this.cleared); clearInterval(this["bracketed"]); }
}
class Other {
	cleared: any;
	ngOnInit() { this.cleared = setInterval(tick, 1000); }
}
`, checkAngular)
	if want := []int{5, 8, 14}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}

func numbered(count int, line string) string {
	var source strings.Builder
	for index := range count {
		fmt.Fprintf(&source, strings.ReplaceAll(line, "#", "%[1]d")+"\n", index)
	}
	return source.String()
}

func TestManyVueMountsInOneScope(t *testing.T) {
	const mounts = 2_000
	lines := cleanupReports(t, `import { onMounted, onUnmounted } from "vue";
declare const tick: () => void;
export function setup() {
`+numbered(mounts, "let timer#: any, other#: any; onMounted(() => { timer# = setInterval(tick, 1000); }); onUnmounted(() => { clearInterval(other#); });")+"}\n", checkVueMount)
	if len(lines) != mounts {
		t.Errorf("%d mounts reported, want %d", len(lines), mounts)
	}
}

func TestManyMountHandlesInOneFile(t *testing.T) {
	const effects = 6_000
	lines := cleanupReports(t, `import { createEffect } from "solid-js";
declare const tick: () => void;
`+numbered(effects, "createEffect(() => { const timer# = setInterval(tick, 1000); save(tick, tick, tick); });"), checkMount)
	if len(lines) != effects {
		t.Errorf("%d effects reported, want %d", len(lines), effects)
	}
}
