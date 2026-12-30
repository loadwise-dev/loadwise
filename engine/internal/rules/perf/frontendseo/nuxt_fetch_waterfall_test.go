package frontendseo

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func nuxtWaterfallContext(t testing.TB, component string) *rule.Context {
	t.Helper()
	const page = "pages/articles.vue"
	script, err := sharedmisc.ExtractComponentScript(page, component)
	if err != nil || script == nil {
		t.Fatalf("extracting script: %v", err)
	}
	filename := page + ".loadwise-script" + script.Extension
	project := testprogram.New(t, map[string]string{
		"package.json": `{"dependencies":{"nuxt":"4"}}`,
		page:           component,
		filename:       script.Text,
	}, func(options *core.CompilerOptions) { options.NoLib = core.TSTrue })
	return rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, filename), "perf")
}

func TestNuxtWaterfallSetupAndDependencies(t *testing.T) {
	const first = `const {data} = await useFetch('/articles');`
	const second = `await useFetch('/tags');`
	for _, test := range []struct {
		name, attributes, body string
		want                   int
	}{
		{"plain setup", "setup", first + second, 1},
		{"factory closing over URL", "setup", `function url(){ return path; }` + first + `const path = data.value.url; await useFetch(url);`, 0},
		{"arrow closing over URL", "setup", `const url = () => path;` + first + `const path = data.value.url; await useFetch(url);`, 0},
		{"independent closure", "setup", `const url = () => path;` + first + `const path = '/tags'; await useFetch(url);`, 1},
		{"setup attribute after quoted angle", `generic="T extends Foo<Bar>" setup`, first + second, 1},
		{"ordinary attribute", "data-setup", first + second, 0},
		{"attribute value", `title="setup"`, first + second, 0},
		{"bound attribute", `:setup="flag"`, first + second, 0},
		{"URL from let", "setup", first + `let path = data.value.url; await useFetch(path);`, 0},
		{"destructured URL", "setup", first + `const { url } = data.value; await useFetch(url);`, 0},
		{"shorthand query", "setup", first + `await useFetch('/tags', {query:{data}});`, 0},
		{"hoisted URL", "setup", first + `await useFetch(makeURL); function makeURL(){return data.value.url}`, 0},
		{"nested URL", "setup", first + `const path = data.value.url; await useFetch(() => path);`, 0},
		{"unrelated local", "setup", first + `let path = "/tags"; await useFetch(path);`, 1},
		{"shadowed parameter", "setup", first + `await useFetch(makeURL); function makeURL(data = "/tags"){return data}`, 1},
		{"lazy read", "setup", first + `await useFetch("/tags",{ lazy: true });`, 0},
		{"write with cache", "setup", first + `await useAsyncData(() => fetch(new Request('/tags', {method:'POST'}), {cache:'no-store'}));`, 0},
		{"aliased write", "setup", first + `const write = new Request('/tags', {method:'PATCH'}); await useAsyncData(() => fetch(write));`, 0},
		{"aliased read", "setup", first + `const read = new Request('/tags', {method:'GET'}); await useAsyncData(() => fetch(read));`, 1},
		{"local Request", "setup", `class Request {}` + first + `await useAsyncData(() => fetch(new Request('/tags')));`, 0},
		{"URL object", "setup", first + `const url = new URL('/tags', base); await useAsyncData(() => fetch(url));`, 1},
		{"dependency reset", "setup", first + `await doWork();` + second, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			context := nuxtWaterfallContext(t, "<template>🗺</template><script "+test.attributes+">"+test.body+"</script>")
			reports := 0
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				if report.RuleID == nuxtFetchWaterfallRuleID {
					reports++
				}
			}
			CheckNuxtFetchWaterfall(context.File, context)
			if reports != test.want {
				t.Errorf("got %d reports, want %d", reports, test.want)
			}
		})
	}
}
