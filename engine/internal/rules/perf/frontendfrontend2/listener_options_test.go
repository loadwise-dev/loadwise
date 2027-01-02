package frontendfrontend2

import "testing"

func TestScrollCancellationDoesNotScheduleLayout(t *testing.T) {
	const layout = `const height = header.offsetHeight; header.style.height = height + "px";`
	for _, sample := range []struct{ setup, handler, want string }{
		{"", `() => { clearTimeout(timer); ` + layout + ` }`, unproven},
		{`function scroll() { window.clearTimeout(timer); ` + layout + ` }`, "scroll", unproven},
		{`const view = { scroll() { clearTimeout(timer); ` + layout + ` } };`, "view.scroll", unproven},
		{"", `() => { clearTimeout(timer); timer = window.setTimeout(() => { ` + layout + ` }, 50); }`, noFinding},
		{"", `() => { clearTimeout(timer); requestAnimationFrame(() => { ` + layout + ` }); }`, noFinding},
		{"", `throttle(() => { ` + layout + ` }, 50)`, noFinding},
	} {
		source := `declare function throttle(callback: () => void, delay: number): () => void;
        export function attach(header: HTMLElement, timer: number) {
            ` + sample.setup + `
            window.addEventListener("scroll", ` + sample.handler + `);
        }`
		if got := findingState(t, "Events.ts", source, "dom-unthrottled-scroll-resize"); got != sample.want {
			t.Errorf("%s: got %q, want %q", sample.handler, got, sample.want)
		}
	}
}

func TestInlineGlobalListenerOptions(t *testing.T) {
	for _, example := range []struct {
		options string
		want    bool
	}{
		{"", true},
		{", true", true},
		{", false", true},
		{", undefined", true},
		{", {capture: true}", true},
		{", {signal: undefined}", true},
		{", {once: false}", true},
		{", {once}", false},
		{", {['once']: true}", false},
		{", {signal}", false},
		{", {['signal']: signal}", false},
		{", { ...options }", false},
		{", options", false},
		{", captureOnly", true},
		{", onceOnly", false},
	} {
		source := `export function attach(signal: AbortSignal, once: boolean, options: AddEventListenerOptions) {
            const captureOnly = {capture: true}, onceOnly = {once: true};
            window.addEventListener("message", () => receive()` + example.options + `);
        }`
		if got := findingState(t, "Events.ts", source, "dom-listener-without-cleanup") != noFinding; got != example.want {
			t.Errorf("options %q: got %t, want %t", example.options, got, example.want)
		}
	}
}

func TestPassiveListenerOptions(t *testing.T) {
	for _, example := range []struct {
		options string
		want    bool
	}{
		{`passiveOptions`, false},
		{`{["passive"]: true}`, false},
		{`{passive: false}`, true},
		{`{passive: true, ...config}`, true},
		{`{...config, passive: true}`, false},
	} {
		source := `export function listen(config: AddEventListenerOptions) {
            const passiveOptions = {passive: true};
            window.addEventListener("wheel", () => update(), ` + example.options + `);
        }`
		if got := findingState(t, "Events.ts", source, "dom-unthrottled-scroll-resize") != noFinding; got != example.want {
			t.Errorf("options %q: got %t, want %t", example.options, got, example.want)
		}
	}
}
