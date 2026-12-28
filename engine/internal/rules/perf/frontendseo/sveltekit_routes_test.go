package frontendseo

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestSvelteExportedLoadName(t *testing.T) {
	for _, test := range []struct {
		source    string
		reexports bool
		want      string
	}{
		{"function load() {}", false, ""},
		{"export function load() {}", false, "load"},
		{"export const other = 0, load = () => 1", false, "load"},
		{"export { pageData as load }", false, "pageData"},
		{"export { pageData as load } from './data'", false, ""},
		{"export { pageData as load } from './data'", true, "pageData"},
		{"export type { load } from './data'", true, ""},
		{"export { type load, value as load }", false, "value"},
	} {
		module := parseComponentSource("/src/routes/+page.ts", test.source)
		got, found := exportedLoadName(module, test.reexports, "load")
		if found != (test.want != "") || got != test.want {
			t.Errorf("exportedLoadName(%q, %t) = %q, %t, want %q", test.source, test.reexports, got, found, test.want)
		}
	}
}

func TestSvelteExportedSsr(t *testing.T) {
	for _, test := range []struct {
		source string
		want   ssrOption
	}{
		{"const ssr = false", ssrUnset},
		{"export const ssr = ((false as const) satisfies boolean)", sveltekitRoutesSsrDisabled},
		{"const enabled = true; export {enabled as ssr}", sveltekitRoutesSsrEnabled},
		{"export {ssr} from './shared'", ssrUnset},
		{"export {missing as ssr}", ssrDynamic},
		{"export let ssr = false; function local(ssr) { ssr = true }", sveltekitRoutesSsrDisabled},
		{"export let ssr = false; function update() { ssr ||= flag }", ssrDynamic},
		{"export let ssr = false; ({ssr} = overrides)", ssrDynamic},
		{"export let ssr = false; ({option:[,ssr=true]} = config)", ssrDynamic},
		{"let toggle = false; export {toggle as ssr}; toggle++", ssrDynamic},
	} {
		if got := exportedSsr("/src/routes/+page.ts", test.source); got != test.want {
			t.Errorf("exportedSsr(%q) = %q, want %q", test.source, got, test.want)
		}
	}
}

func TestSvelteLayoutResetAndRouteOptions(t *testing.T) {
	const root = "/app/src/routes"
	const group = root + "/(public)"
	const directory = group + "/a/b"
	fileSystem := vfstest.FromMap(map[string]string{
		directory + "/+layout@(public).svelte": "",
		directory + "/+page.ts":                "export const ssr = true",
		directory + "/+page.js":                "export const ssr = false",
		directory + "/+page.server.ts":         "export const ssr = false",
		group + "/+layout.ts":                  "export const ssr = false",
		root + "/+layout.server.js":            "export {load} from './lib'",
	}, true)
	context := &rule.Context{Scan: &rule.Scan{FS: fileSystem}}
	page := &svelteKitPageInfo{routesDirectory: root, directory: directory}
	if got := effectiveLayoutDirectories(context, page); !slices.Equal(got, []string{directory, group, root}) {
		t.Errorf("layout reset traversed %v", got)
	}
	if skip, known := skipsServer(context, page); !known || skip {
		t.Errorf("expected +page.ts to win, got skip=%t, known=%t", skip, known)
	}
	if !hasRouteLoad(context, page) {
		t.Error("missing re-exported root load")
	}
	reset := ""
	page.resetTarget = &reset
	if got := effectiveLayoutDirectories(context, page); !slices.Equal(got, []string{root}) {
		t.Errorf("empty reset traversed %v", got)
	}
	reset = "missing"
	if got := effectiveLayoutDirectories(context, page); len(got) != 0 {
		t.Errorf("unresolved reset traversed %v", got)
	}
}

func TestSvelteTitleMarkup(t *testing.T) {
	for _, test := range []struct {
		markup string
		want   bool
	}{
		{"<title>Outside the head</title>", false},
		{"<svelte:head><title>\uFEFF </title></svelte:head>", false},
		{"<!--<svelte:head><title>Hidden</title></svelte:head>-->", false},
		{"<svelte:head></svelte:head><svelte:head><title>🧭</title></svelte:head>", true},
		{"<PageSeo/>", true},
	} {
		if got := writesTitle(test.markup); got != test.want {
			t.Errorf("writesTitle(%q) = %t", test.markup, got)
		}
	}
	if got := stripHtmlComments("🍐<!--one-->文<!--two-->!<!--open"); got != "🍐文!" {
		t.Errorf("stripped markup %q", got)
	}
}
