package frontendfrontend2

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	noFinding = "no finding"
	confirmed = "confirmed"
	unproven  = ""
	// ownedObserver is the rule's reason for an observer that nothing disconnects.
	ownedObserver = "An observer attached to an element the component owns is collected with that element; it leaks when attached to document-level targets."
)

// findingState is the reason of the rule's only finding in the file, confirmed when the rule has proven it, or noFinding.
func findingState(t *testing.T, fileName, source, ruleID string) string {
	t.Helper()
	project := testprogram.New(t, map[string]string{fileName: source}, func(options *core.CompilerOptions) {
		options.Lib = []string{"lib.dom.d.ts", "lib.esnext.d.ts"}
	})
	file := project.File(t, fileName)
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	reason, found := noFinding, 0
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.RuleID == ruleID {
			reason = report.ContextualReason
			if report.Details != nil && reason == "" {
				reason = confirmed
			}
			found++
		}
	}
	for _, node := range tsx.Preorder(file) {
		CheckFrontendNode(node, context)
	}
	if found > 1 {
		t.Fatalf("%d findings", found)
	}
	return reason
}

func TestReactEffectCleanup(t *testing.T) {
	for name, test := range map[string]struct{ body, want string }{
		"discarded interval":        {`setInterval(tick, 1000);`, confirmed},
		"kept interval":             {`timer.current = setInterval(tick, 1000);`, unproven},
		"unnamed listener":          {`window.addEventListener("focus", () => tick());`, confirmed},
		"named listener":            {`window.addEventListener("focus", tick);`, unproven},
		"listener that runs once":   {`window.addEventListener("focus", () => tick(), { once: true });`, unproven},
		"listener with a signal":    {`window.addEventListener("focus", () => tick(), { signal });`, unproven},
		"listener with capture":     {`document.addEventListener("click", () => tick(), true);`, confirmed},
		"listener with a name":      {`window.addEventListener("focus", function once() { window.removeEventListener("focus", once); });`, unproven},
		"cleanup in the branch":     {`if (open) { window.addEventListener("focus", tick); other(); return () => window.removeEventListener("focus", tick); } return () => undefined;`, noFinding},
		"cleanup after the branch":  {`let id; if (open) { id = setInterval(tick, 9); } return () => { if (typeof id !== "undefined") clearInterval(id); };`, noFinding},
		"cleanup of another branch": {`if (open) { window.addEventListener("focus", tick); return; } return () => window.removeEventListener("focus", tick);`, unproven},
		"cleanup of another event":  {`if (open) { window.addEventListener("focus", tick); return () => window.removeEventListener("blur", tick); } return () => undefined;`, unproven},
		"early return":              {`window.addEventListener("focus", tick); if (open) return; return () => window.removeEventListener("focus", tick);`, unproven},
		"skipped cleanup":           {`window.addEventListener("focus", tick); return () => { if (other) window.removeEventListener("focus", tick); };`, unproven},
		"cleanup under one test":    {`if (open && other) window.addEventListener("focus", tick); return () => { if (open && other) window.removeEventListener("focus", tick); };`, noFinding},
		"timeout function":          {`timer.current = setInterval(tick, 9); return () => clearTimeout(timer.current);`, noFinding},
		"conditional handle":        {`const id = open ? setInterval(tick, 9) : undefined; return () => clearInterval(id);`, noFinding},
		"unobserve":                 {`const seen = new ResizeObserver(tick); seen.observe(node); return () => seen.unobserve(node);`, noFinding},
		"unobserve when observed":   {`const seen = new ResizeObserver(tick); const box = other.box; if (box) { seen.observe(box); } return () => { if (box) { seen.unobserve(box); } };`, noFinding},
		"exit before observing":     {`const seen = new ResizeObserver(tick); if (!open) return; seen.observe(node); return () => seen.disconnect();`, noFinding},
		"unobserve in another case": {`const seen = new ResizeObserver(tick); if (open) { seen.observe(node); } return () => { if (!open) { seen.unobserve(node); } };`, ownedObserver},
		"exit after observing":      {`const seen = new ResizeObserver(tick); seen.observe(node); if (!open) return; return () => seen.disconnect();`, ownedObserver},
		"unobserve one of two":      {`const seen = new ResizeObserver(tick); seen.observe(node); seen.observe(other); return () => seen.unobserve(node);`, ownedObserver},
		"optional handle":           {`const seen = open ? new ResizeObserver(tick) : null; seen?.observe(node); return () => { seen?.disconnect(); };`, noFinding},
		"list of handles":           {`const all: ResizeObserver[] = []; const seen = new ResizeObserver(tick); all.push(seen); return () => { all.forEach((item) => item.disconnect()); };`, noFinding},
		"list of functions":         {`const all: (() => void)[] = []; const id = setInterval(tick, 9); all.push(() => clearInterval(id)); return () => { for (const stop of all) stop(); };`, noFinding},
		"cleanup on one path only":  {`window.addEventListener("focus", tick); if (open) { return () => window.removeEventListener("focus", tick); }`, unproven},
		"cleanup that may stop":     {`window.addEventListener("focus", tick); return () => { if (other.done) return; window.removeEventListener("focus", tick); };`, unproven},
		"cleanup without a handle":  {`timer.current = setInterval(tick, 9); return () => { if (!timer.current) return; clearTimeout(timer.current); };`, noFinding},
		"cleanup by window size":    {`window.addEventListener("focus", tick); return () => { if (window.innerWidth > 9) window.removeEventListener("focus", tick); };`, unproven},
		"cleanup when in a page":    {`window.addEventListener("focus", tick); return () => { if (typeof window !== "undefined") window.removeEventListener("focus", tick); };`, noFinding},
		"cleanup of the other case": {`let id: any; if (open) { tick(); } else { id = setInterval(tick, 9); } return () => { if (open) clearInterval(id); };`, unproven},
		"cleanup that is stored":    {`const id = setInterval(tick, 9); return () => { other.stop = () => clearTimeout(id); };`, unproven},
		"other timer":               {`const id = setInterval(tick, 9); return () => clearTimeout(other);`, unproven},
		"unobserve another element": {`const seen = new ResizeObserver(tick); seen.observe(node); return () => seen.unobserve(other);`, ownedObserver},
		"list that only prints":     {`const all: any[] = []; const id = setInterval(tick, 9); all.push(id); return () => { all.forEach((item) => console.log(item)); };`, unproven},
		"list of timers":            {`const all: any[] = []; all.push(setInterval(tick, 9)); return () => all.forEach(clearInterval);`, noFinding},
		"ref that marks the start":  {`if (timer.current) return; timer.current = true; setInterval(tick, 9);`, unproven},
		"page that marks the start": {`if (!other.started) { other.started = true; window.addEventListener("focus", () => tick()); }`, unproven},
		"test of another value":     {`if (!other.started) return; setInterval(tick, 9);`, confirmed},
		"cleanup from a helper":     {`if (open) { const id = setInterval(tick, 9); return other.track(id); }`, unseenCleanupReason},
		"cleanup kept elsewhere":    {`if (open) { setInterval(tick, 9); return tick; }`, unseenCleanupReason},
		"cleanup on the second end": {`if (open) { const id = setInterval(tick, 9); if (other.done) return tick; return () => clearInterval(id); }`, unseenCleanupReason},
		"generator cleanup":         {`window.addEventListener("focus", tick); return function* () { window.removeEventListener("focus", tick); };`, unproven},
		"cleanup lost in finally":   {`try { if (open) { window.addEventListener("focus", tick); return () => window.removeEventListener("focus", tick); } } finally { return; }`, unproven},
		"cleanup after finally":     {`try { if (open) { window.addEventListener("focus", tick); return () => window.removeEventListener("focus", tick); } } finally { tick(); }`, noFinding},
		"list that is not used":     {`const all: ResizeObserver[] = []; const seen = new ResizeObserver(tick); all.push(seen); return () => { tick(); };`, ownedObserver},
	} {
		source := `import { useEffect, useRef } from "react";
declare const tick: () => void, other: any, node: Element, signal: AbortSignal;
export function Clock({ open }: { open: boolean }) { const timer = useRef<any>(); useEffect(() => { ` + test.body + ` }, [open]); return null; }`
		got := findingState(t, "Clock.tsx", source, "react-missing-cleanup")
		if got != test.want {
			t.Errorf("%s: got %q, want %q", name, got, test.want)
		}
	}
}

func TestCleanupOfAnAsyncEffectNeverRuns(t *testing.T) {
	const source = `import { useEffect } from "react"; declare const tick: () => void;
export function Clock() { useEffect(async () => { const id = setInterval(tick, 9); return () => clearTimeout(id); }); return null; }`
	if got := findingState(t, "Clock.tsx", source, "react-missing-cleanup"); got != unproven {
		t.Errorf("got %q", got)
	}
}

func TestLeakOfTheAppRootIsUnproven(t *testing.T) {
	const effect = `() => { useEffect(() => { setInterval(() => {}, 1000); }); return null; };`
	for name, test := range map[string]struct {
		file, source string
		shown        bool
	}{
		"component":        {"Clock.tsx", `export const Clock = ` + effect, true},
		"component folder": {"Clock/index.tsx", `export const Clock = ` + effect, true},
		"root name":        {"Clock.tsx", `export const App = ` + effect, false},
		"root file":        {"App.tsx", `export const Clock = ` + effect, false},
		"file that mounts": {"start.tsx", `declare const createRoot: any; const Clock = ` + effect + ` createRoot(document.body).render(Clock);`, false},
	} {
		got := findingState(t, test.file, `import { useEffect } from "react"; `+test.source, "react-missing-cleanup")
		if got == noFinding || (got == confirmed) != test.shown {
			t.Errorf("%s: got %q", name, got)
		}
	}
}

func TestLeakOfAnEffectThatRunsOncePerMount(t *testing.T) {
	for effect, shown := range map[string]bool{
		`() => { setInterval(tick, 9); }, []`:                                false,
		`() => { setInterval(tick, 9); }, [dispatch, setOpen, node.current]`: false,
		`() => { setInterval(tick, 9); }, [LIMIT, load]`:                     false,
		`() => { setInterval(tick, 9); }, [save]`:                            true,
		`() => { setInterval(tick, 9); }, [open, dispatch]`:                  true,
		`() => { setInterval(tick, 9); }`:                                    true,
		`() => { setInterval(tick, 9); return () => tick(); }, []`:           true,
		`() => { setInterval(tick, 9); return undefined; }, []`:              false,
	} {
		source := `import { useCallback, useEffect } from "react"; declare const tick: () => void, node: any, dispatch: any; const LIMIT = 3;
export function Clock({ open, setOpen }: any) { const load = useCallback(tick, []); const save = useCallback(tick, [open]); useEffect(` + effect + `); return null; }`
		if got := findingState(t, "Clock.tsx", source, "react-missing-cleanup"); got == noFinding || (got == confirmed) != shown {
			t.Errorf("%s: got %q", effect, got)
		}
	}
}

func TestVueMountCleanup(t *testing.T) {
	for name, test := range map[string]struct {
		body  string
		shown bool
	}{
		"discarded interval":         {`setInterval(tick, 1000);`, true},
		"kept interval":              {`const id = setInterval(tick, 1000);`, false},
		"unnamed listener":           {`document.addEventListener("click", () => tick());`, false},
		"named listener":             {`document.addEventListener("click", tick);`, false},
		"unproven one before proven": {`document.addEventListener("click", tick); setInterval(tick, 1000);`, true},
	} {
		source := `import { onMounted } from "vue"; declare const tick: () => void; export function useClock() { onMounted(() => { ` + test.body + ` }); }`
		if got := findingState(t, "clock.ts", source, "vue-watch-missing-cleanup"); got == noFinding || (got == confirmed) != test.shown {
			t.Errorf("%s: got %q", name, got)
		}
	}
}

func TestSvelteObserverThatStopsWatching(t *testing.T) {
	for body, want := range map[string]bool{
		`const seen = new ResizeObserver(() => {}); seen.observe(node); return () => seen.unobserve(node);`:                              false,
		`const seen = new ResizeObserver(() => {}); seen.observe(node);`:                                                                 true,
		`const seen = new ResizeObserver(() => {}); seen.observe(node); seen.observe(document.body); return () => seen.unobserve(node);`: true,
	} {
		source := `import { onMount } from "svelte"; declare const node: Element; export function start() { onMount(() => { ` + body + ` }); }`
		if got := findingState(t, "start.ts", source, "svelte-missing-cleanup"); (got != noFinding) != want {
			t.Errorf("%s: got %q", body, got)
		}
	}
}

func TestResizeHandlerOfAComponent(t *testing.T) {
	const reads = `{ this.width = document.body.clientWidth; }`
	const unfollowed = "This check could not follow the handler to its body, so its cost could not be judged."
	const cheap = "The handler measures no layout, so it may be cheap enough to run on every event; dismiss it if it is."
	const geometry = "Handler only reads geometry to update state without writing to the DOM."
	for name, test := range map[string]struct{ source, want string }{
		"method":               {`class Panel { width = 0; start() { window.addEventListener("resize", this.measure); } measure() ` + reads + ` }`, geometry},
		"bound field":          {`class Panel { width = 0; bound = this.measure.bind(this); start() { window.addEventListener("resize", this.bound); } measure() ` + reads + ` }`, geometry},
		"bound function":       {`class Panel { width = 0; bound = measure.bind(this); start() { window.addEventListener("resize", this.bound); } } function measure(this: Panel) ` + reads, geometry},
		"arrow field":          {`class Panel { width = 0; start() { window.addEventListener("resize", this.measure); } measure = () => ` + reads + ` }`, geometry},
		"throttled":            {`declare const throttle: any; class Panel { start() { window.addEventListener("resize", this.measure); } measure = throttle(() => {}); }`, noFinding},
		"options":              {`export default { mounted() { window.addEventListener("resize", this.measure); }, methods: { measure() ` + reads + ` } };`, geometry},
		"moves element":        {`declare const bar: any; class Panel { start() { window.addEventListener("resize", this.place); } place() { bar.style.left = document.body.clientWidth + "px"; } }`, ""},
		"own position":         {`class Panel { scrollTop = 0; start() { window.addEventListener("scroll", this.measure); } measure() { this.scrollTop = document.body.scrollTop; } }`, geometry},
		"kept position":        {`const state = { scrollTop: 0 }; window.addEventListener("scroll", () => { state.scrollTop = document.body.scrollTop; });`, geometry},
		"other factory":        {`declare const make: any; class Panel { start() { window.addEventListener("resize", this.measure); } measure = make(() => {}); }`, unfollowed},
		"helper":               {`class Panel { width = 0; start() { window.addEventListener("scroll", this.measure, { passive: true }); } measure() { this.read(); } read() ` + reads + ` }`, geometry},
		"helper in a callback": {`class Panel { width = 0; start() { window.addEventListener("scroll", this.measure); } measure() { [1].forEach(() => this.read()); } read() ` + reads + ` }`, geometry},
		"later helper":         {`class Panel { width = 0; start() { window.addEventListener("scroll", this.measure); } measure() { this.later(); } later() { requestAnimationFrame(() => ` + reads + `); } }`, cheap},
		"elsewhere":            {`declare const panel: { measure: () => void }; window.addEventListener("resize", panel.measure);`, unfollowed},
	} {
		if got := findingState(t, "panel.ts", test.source+"\nexport {};", "dom-unthrottled-scroll-resize"); got != test.want {
			t.Errorf("%s: got %q, want %q", name, got, test.want)
		}
	}
}
