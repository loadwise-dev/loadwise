package frontendseo

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func svelteFetchContext(t testing.TB, filename, text string) *rule.Context {
	t.Helper()
	files := map[string]string{
		"package.json": `{"dependencies":{"@sveltejs/kit":"2"}}`,
		filename:       text,
	}
	if filename == "src/routes/+page.svelte" {
		script, err := sharedmisc.ExtractComponentScript(filename, text)
		if err != nil || script == nil {
			t.Fatalf("extracting script: %v", err)
		}
		filename += ".loadwise-script" + script.Extension
		files[filename] = script.Text
	}
	project := testprogram.New(t, files, func(options *core.CompilerOptions) { options.NoLib = core.TSTrue })
	return rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, filename), "perf")
}

func svelteLoadFetchReports(t *testing.T, source string) int {
	t.Helper()
	context := svelteFetchContext(t, "src/routes/+page.ts", source)
	reports := 0
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.RuleID == "svelte-load-fetch-waterfall" {
			reports++
		}
	}
	CheckSvelteLoadWaterfall(context.File, context)
	return reports
}

func TestSvelteLoadFetchBindings(t *testing.T) {
	for _, test := range []struct {
		parameter, callee string
		want              int
	}{
		{"{ fetch }", "fetch", 1},
		{"{ fetch: request }", "request", 1},
		{"{ ['fetch']: request }", "request", 1},
		{"{ other: fetch }", "fetch", 0},
		{"{ ...fetch }", "fetch", 0},
		{"{ nested: { fetch } }", "fetch", 0},
		{"{ [field]: fetch }", "fetch", 0},
		{"event", "event.fetch", 1},
		{"event", "event['fetch']", 1},
		{"event", "event[field]", 0},
		{"event", "fetch", 1},
		{"event, { fetch }", "fetch", 0},
	} {
		t.Run(test.parameter+" "+test.callee, func(t *testing.T) {
			source := "export async function load(" + test.parameter + ") { const posts = await " + test.callee + "('/api/posts'); const tags = await " + test.callee + "('/api/tags'); return { posts, tags }; }"
			if reports := svelteLoadFetchReports(t, source); reports != test.want {
				t.Fatalf("load fetch reports = %d, want %d", reports, test.want)
			}
		})
	}
}

func TestSvelteLoadLocalFetchAlias(t *testing.T) {
	for _, test := range []struct {
		declaration string
		want        int
	}{
		{"const request = event.fetch", 1},
		{"const request = (event)['fetch']", 1},
		{"const request = other.fetch", 0},
		{"let request = event.fetch; request = other.fetch", 0},
	} {
		source := "export async function load(event) { " + test.declaration + "; const posts = await request('/api/posts'); const tags = await request('/api/tags'); return { posts, tags }; }"
		if reports := svelteLoadFetchReports(t, source); reports != test.want {
			t.Errorf("%s: load fetch reports = %d, want %d", test.declaration, reports, test.want)
		}
	}
}

func TestSvelteClientStateArray(t *testing.T) {
	const write = "posts.push(...responseRows)"
	for _, test := range []struct {
		name, declaration, update string
		want                      int
	}{
		{"mutable rune", "let posts = $state([])", write, 1},
		{"constant rune", "const posts = $state([])", write, 1},
		{"plain constant", "const posts = []", write, 0},
		{"shadowed rune", "const $state = value => value; const posts = $state([])", write, 0},
		{"server data", "const posts = $state(data.posts)", write, 0},
		{"unrelated update", "const posts = $state([])", "console.log(responseRows); posts.push('ready')", 0},
		{"shadowed binding", "const posts = $state([])", "const posts = []; " + write, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			component := `<script>
import { onMount } from 'svelte';
` + test.declaration + `;
onMount(async () => {
	const response = await fetch('/api/posts');
	const responseRows = await response.json();
	` + test.update + `;
});
</script>
{#each posts as post}<p>{post.title}</p>{/each}`
			context := svelteFetchContext(t, "src/routes/+page.svelte", component)
			reports := 0
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				if report.RuleID == "svelte-client-fetched-page-content" {
					reports++
				}
			}
			CheckSvelteKitPage(context.File, context)
			if reports != test.want {
				t.Fatalf("onMount fetch reports = %d, want %d", reports, test.want)
			}
		})
	}
}
