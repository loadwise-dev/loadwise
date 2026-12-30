package frontendfrontend2

import "testing"

func TestEffectFetchOptions(t *testing.T) {
	const body = `import { useEffect } from "react";
        export function Panel({ url, init }: {url: string; init: RequestInit}) {
            useEffect(() => {
                const controller = new AbortController();
                const options = { signal: controller.signal };
                const write = { method: "POST" };
                const read = new Request(url, options);
                const field = "signal";
                `
	const cleanup = `
                return () => controller.abort();
            }, [url]);
        }`
	const ignoredMutation = "Fire-and-forget mutating request whose response is unused."
	for _, example := range []struct {
		call, want string
	}{
		{`fetch(url);`, unproven},
		{`fetch(url, {signal: null});`, unproven},
		{`fetch(url, {signal: undefined});`, unproven},
		{`fetch(url, {["signal"]: controller.signal});`, noFinding},
		{`fetch(url, {[field]: controller.signal});`, noFinding},
		{`fetch(url, {...options});`, noFinding},
		{`fetch(url, {...init, signal: null});`, unproven},
		{`fetch(url, {signal: null, ...init});`, noFinding},
		{`fetch(new Request(url, options));`, noFinding},
		{`fetch(read, {cache: "no-cache"});`, noFinding},
		{`fetch(read, {signal: null});`, unproven},
		{`const reset = null; fetch(read, {signal: reset});`, unproven},
		{`const signal = null; fetch(read, {signal});`, unproven},
		{`const reset = null; const signal = reset; fetch(read, {signal});`, unproven},
		{`const signal = undefined; fetch(read, {signal});`, noFinding},
		{`let signal = null; signal = controller.signal; fetch(read, {signal});`, noFinding},
		{`const verb = "GET"; fetch(new Request(url, write), {method: verb}).then(save);`, unproven},
		{`const method = "post"; fetch(url, {method}).then(save);`, mutationReason},
		{`let method = "POST"; method = "GET"; fetch(url, {method}).then(save);`, unproven},
		{`const verb = "pAtCh"; fetch(url, {method: verb}).then(save);`, mutationReason},
		{`fetch(new Request(url, write), {method: undefined}).then(save);`, mutationReason},
		{`fetch(new Request(read));`, noFinding},
		{`fetch(new Request(new Request(url, options)), {signal: undefined});`, noFinding},
		{`fetch(new Request(read, {signal: null}));`, unproven},
		{`fetch(new Request(new Request(url, write), {cache:"no-store"})).then(save);`, mutationReason},
		{`fetch(new Request(new Request(url, write), {method:"gEt"})).then(save);`, unproven},
		{`fetch(new Request(new Request(url, write)), {method:"GET"}).then(save);`, unproven},
		{`{ class Request { constructor(...args:any[]){} } fetch(new Request(url, options)); }`, unproven},
		{`fetch(new Request(url));`, unproven},
		{`fetch(new Request(url, {method: "PATCH"})).then(save);`, mutationReason},
		{`fetch(url, write).then(save);`, mutationReason},
		{`fetch(url, write);`, ignoredMutation},
		{`void fetch(url, {["method"]: "put"});`, ignoredMutation},
		{`fetch(new Request(url, write), {method: "GET"});`, unproven},
		{`fetch(url, init);`, noFinding},
	} {
		if got := findingState(t, "Panel.tsx", body+example.call+cleanup, "react-fetch-in-effect-no-abort"); got != example.want {
			t.Errorf("%s: got %q, want %q", example.call, got, example.want)
		}
	}
}
