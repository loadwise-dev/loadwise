package frontend

import (
	"strings"
	"testing"
)

func TestListenerCleanupFixRequiresStableLocalHandler(t *testing.T) {
	const register = `window.addEventListener("resize", listen, {capture: true, passive: false});`
	const local = `const listen = () => draw();`
	for _, example := range []struct {
		body  string
		offer bool
	}{
		{local + register, true},
		{local + "listen();" + register, true},
		{`const listen = function () { draw(); };` + register, true},
		{`function listen() { draw(); }` + register, true},
		{register, false},
		{`let listen = () => draw();` + register, false},
		{`const listen = sharedListener;` + register, false},
		{`const {listen} = controls;` + register, false},
		{register + local, false},
		{`function listen() { draw(); }` + register + `queueMicrotask(() => { listen = other; });`, false},
		{`function listen() { draw(); }` + register + `[listen] = replacement;`, false},
		{local + register + `return () => dispose();`, false},
		{local + `window.addEventListener("resize", listen, {capture: phase});`, false},
		{local + `if (enabled) { ` + register + ` }`, false},
	} {
		source := `useEffect(() => {` + example.body + `}, [draw]);`
		result := domListenerCleanupFix(frontendCallInput(t, source, "addEventListener"))
		if (result != nil) != example.offer {
			t.Errorf("%s: offered = %t, want %t", example.body, result != nil, example.offer)
		}
		if result != nil && (len(result.Edits) != 1 || !strings.Contains(result.Edits[0].NewText, `window.removeEventListener("resize", listen, true)`)) {
			t.Errorf("%s: incorrect release %#v", example.body, result.Edits)
		}
	}
}

func TestOnPushFixChecksMetadataAndImportBindings(t *testing.T) {
	for _, example := range []struct {
		setup, options string
		offer          bool
	}{
		{"", `template: "hello"`, true},
		{"", `["template"]: "hello"`, true},
		{"", `["changeDetection"]: existing`, false},
		{"", `template: "hello", ...{template: "other"}`, false},
		{"", `...{changeDetection: existing}`, false},
		{"", `...settings, template: "hello"`, false},
		{"", `[property]: existing`, false},
		{`const ChangeDetectionStrategy = local;`, `template: "hello"`, false},
		{`import {Strategy as ChangeDetectionStrategy} from "./strategy";`, `template: "hello"`, false},
		{`import {ChangeDetectionStrategy} from "@angular/core";`, `template: "hello"`, true},
	} {
		source := `import {Component as Decorate} from "@angular/core";` + example.setup + `@Decorate({` + example.options + `}) class Panel {}`
		input := frontendCallInput(t, source, "Decorate")
		result := angularOnPushFix(input)
		if (result != nil) != example.offer {
			t.Errorf("%s: offered = %t, want %t", source, result != nil, example.offer)
		}
	}
}
