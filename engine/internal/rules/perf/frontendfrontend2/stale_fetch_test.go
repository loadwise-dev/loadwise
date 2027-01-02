package frontendfrontend2

import (
	"strings"
	"testing"
)

func TestStaleFetchResult(t *testing.T) {
	const source = `import { useEffect, useState } from "react";
	export function Details(props: { base: string; id: string }) {
		const { base = "/api", id } = props;
		const [item, setItem] = useState();
		useEffect(() => {
			const load = async () => {
				try {
					const response = await fetch(` + "`${base}/items/${id}`" + `, { method: "get" });
					const payload = await response.json();
					const { record } = payload;
					if (record) { setItem(record); }
				} catch (error) { console.warn(error); }
			};
			void load();
		}, [base, id]);
		return item;
	}`
	const direct = `import { useEffect, useState as state } from "react";
	export function Details({ url }: { url: string }) {
		const [item, update] = state();
		useEffect(() => {
			const load = async () => {
				const response = await fetch(url);
				const payload = await response.json();
				update(payload);
			};
			load();
		}, [url]);
		return item;
	}`
	directWithType := func(inputType string) string {
		return strings.Replace(direct, "url: string", "url: "+inputType, 1)
	}
	for _, sample := range []struct {
		name, before, after string
		shown               bool
	}{
		{"template and selected field", "", "", true},
		{"whole result", source, direct, true},
		{"alternative URLs", source, directWithType("'/a' | '/b'"), true},
		{"single URL", source, directWithType("'/fixed'"), false},
		{"inherited request signal", source, directWithType("Request"), false},
		{"possible request input", source, directWithType("string | Request"), false},
		{"untyped input", source, directWithType("any"), false},
		{"fixed URL", "`${base}/items/${id}`", "'/items'", false},
		{"different dependency", "[base, id]", "[props]", false},
		{"once", "[base, id]", "[]", false},
		{"mutation", "method: \"get\"", "method: 'POST'", false},
		{"unknown method", "method: \"get\"", "method: id", false},
		{"signal", "method: \"get\"", "signal: AbortSignal.timeout(500)", false},
		{"cleanup", "void load();", "void load(); return () => cancel();", false},
		{"stale guard", "if (record)", "if (record && current.current === id)", false},
		{"early return", "if (record)", "if (request.current !== id) return; if (record)", false},
		{"unused loader", "void load();", "void 0;", false},
		{"another response", "response.json()", "other.json()", false},
		{"unrelated write", "setItem(record)", "setItem(null)", false},
		{"custom setter", "useState();", "otherHook();", false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			code := strings.Replace(source, sample.before, sample.after, 1)
			got := findingState(t, "Details.tsx", code, "react-fetch-in-effect-no-abort")
			if (got == confirmed) != sample.shown {
				t.Fatalf("got %q, want confirmed=%t", got, sample.shown)
			}
		})
	}
}
