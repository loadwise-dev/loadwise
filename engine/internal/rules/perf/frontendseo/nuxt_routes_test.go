package frontendseo

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestConfiguredPagePattern(t *testing.T) {
	scan := &rule.Scan{}
	const directory = "site/pages.v2"
	pattern := configuredPagePattern(scan, directory)
	if pattern != configuredPagePattern(scan, directory) ||
		pattern == configuredPagePattern(scan, "other") ||
		pattern == configuredPagePattern(&rule.Scan{}, directory) {
		t.Fatal("expected one matcher per scan and directory")
	}
	match := pattern.Exec("SITE/pages.v2/index.vue")
	if match == nil || match.Groups[1] != "index" || pattern.Test("site/pagesXv2/index.vue") {
		t.Fatal("custom page matching lost case folding, escaping or the route capture")
	}
}

func TestNormalizeNuxtSubdir(t *testing.T) {
	for _, test := range []struct{ input, want string }{
		{"\ufeff ././content\\pages///  ", "content/pages"},
		{"//pages//post//", "pages//post"},
		{"./../posts", ""},
		{"foo/../posts", ""},
		{"././", ""},
		{"foo/./posts", "foo/./posts"},
	} {
		if got := normalizeRelativeSubdir(test.input); got != test.want {
			t.Errorf("normalizeRelativeSubdir(%q) = %q, want %q", test.input, got, test.want)
		}
	}
	const directory = `[pages].*(foo)^${bar}|+?\`
	pattern := jsre.MustCompile("^"+escapeRegExp(directory)+"$", "i")
	if !pattern.Test(directory) || pattern.Test("pages") {
		t.Errorf("incorrect escaping of %q", directory)
	}
}

func TestNuxtPluginCandidates(t *testing.T) {
	roots := []string{"/pkg", "/pkg/app"}
	for _, test := range []struct {
		src  string
		want []string
	}{
		{" @@/plugins/site.MTS ", []string{"/pkg/plugins/site"}},
		{"~~/./plugins/dev.cjs", []string{"/pkg/plugins/dev"}},
		{"~/plugins/page", []string{"/pkg/plugins/page", "/pkg/app/plugins/page"}},
		{"@/plugins/component.tsx", []string{"/pkg/plugins/component.tsx", "/pkg/app/plugins/component.tsx"}},
		{"./plugins/.ts", []string{"/pkg/plugins/.ts", "/pkg/app/plugins/.ts"}},
		{"@/", nil},
	} {
		if got := resolvePluginCandidates(test.src, "/pkg", roots); !slices.Equal(got, test.want) {
			t.Errorf("resolvePluginCandidates(%q) = %q, want %q", test.src, got, test.want)
		}
	}
}

func TestNuxtConfiguredPageAndPlugins(t *testing.T) {
	const root = "/site"
	const configFile = root + "/nuxt.config.ts"
	fileSystem := vfstest.FromMap(map[string]string{
		root + "/package.json": `{"dependencies":{"nuxt":"4"}}`,
		configFile: `export default defineNuxtConfig({
			srcDir: "src",
			dir: { pages: "./[posts]///" },
			plugins: [
				{src: "~/plugins/a", mode: "client"},
				{src: "~/plugins/b", mode: "client"},
				"~/plugins/a",
				"@@/extra.ts",
			],
		})`,
		root + "/src/plugins/a.mts": "",
		root + "/src/plugins/a.js":  "",
	}, true)
	context := &rule.Context{Scan: &rule.Scan{FS: fileSystem, CurrentDirectory: root}}
	page := nuxtPage(context, parseComponentSource(root+"/src/[posts]/😀/index.vue.loadwise-script.ts", ""))
	if page == nil || page.pagesDirectory != root+"/src/[posts]" || !slices.Equal(page.segments, []string{"😀", "index"}) {
		t.Fatalf("unexpected configured page %#v", page)
	}
	clientOnly, registered := configuredPlugins(context, configFile, root, []string{page.sourceDirectory})
	if !slices.Equal(clientOnly.Values(), []string{root + "/src/plugins/b"}) || !slices.Equal(registered, []string{root + "/src/plugins/a.mts", root + "/src/plugins/a.js", root + "/extra.ts"}) {
		t.Errorf("unexpected client-only %q, registered %q", clientOnly.Values(), registered)
	}
}

func TestNuxtPageFindingOrder(t *testing.T) {
	const component = "/site/pages/posts.vue"
	const filename = component + ".loadwise-script.ts"
	const setup = "const items = ref([]); onMounted(async () => { items.value = await $fetch('/posts') });"
	fileSystem := vfstest.FromMap(map[string]string{
		"/site/package.json": `{"dependencies":{"nuxt":"4"}}`,
		component:            "<script setup>" + setup + "</script><template>{{ items }}</template>",
		filename:             setup + "\nexport {}",
	}, true)
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{filename}, tspath.ComparePathsOptions{CurrentDirectory: "/site"}),
		Host:           compiler.NewCompilerHost("/site", fileSystem, "/", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	scan := &rule.Scan{FS: fileSystem, CurrentDirectory: "/site"}
	job := &rule.Program{Scan: scan, TS: program, FS: fileSystem, Checker: typeChecker}
	defer job.Track()()
	context := rule.NewContext(scan, job, program.GetSourceFile(filename), "perf")
	var got []string
	context.Reporter = func(context *rule.Context, reported rule.Report) {
		node, id := reported.Node, reported.RuleID
		got = append(got, id+" "+context.NodeText(node))
	}
	CheckNuxtPage(context.File, context)
	want := []string{"nuxt-missing-route-metadata const items = ref([]);", "nuxt-client-fetched-page-content $fetch('/posts')"}
	if !slices.Equal(got, want) {
		t.Errorf("reports %q, want %q", got, want)
	}
}

func TestNuxtPageHosts(t *testing.T) {
	for _, test := range []struct {
		markup string
		want   bool
	}{
		{"<main><NuxtPage /></main>", true},
		{"<NuxtPage><section></section></NuxtPage\u00a0>", true},
		{"<NuxtPage/>content", false},
		{"<NuxtPageExtra/>", false},
		{"<NuxtPage/> <div>ابن</div>", false},
	} {
		if got := onlyHostsNestedPages(test.markup); got != test.want {
			t.Errorf("onlyHostsNestedPages(%q) = %v", test.markup, got)
		}
	}
}

func TestNuxtPageTitleExecution(t *testing.T) {
	for _, test := range []struct {
		script string
		want   bool
	}{
		{"definePageMeta({title: 'Page'})", false},
		{"useHead({titleTemplate: '%s %SEPARATOR'})", false},
		{"useServerHead({titleTemplate: '%s %separator Hello'})", true},
		{"useSeoMeta({title: ' \u00a0'})", false},
		{"useHead({title: undefined})", false},
		{"useHead({...options})", true},
		{"useHead({title})", true},
		{"if (false) useHead({title:'No'})", false},
		{"if (false) {} else useHead({title:'Yes'})", true},
		{"function setup() {useHead({title:'Unused'})}", false},
		{"onMounted(() => useHead({title:'Callback'}))", false},
		{"const start = () => next(); function next(){ start(); useContentHead({title:'Here'}) } start()", true},
		{"function loop(){loop()} loop()", false},
	} {
		file := parseComponentSource("page.ts", test.script)
		if got := setsPageTitleSyntax(file); got != test.want {
			t.Errorf("setsPageTitleSyntax(%q) = %v", test.script, got)
		}
	}
}

func TestNuxtDefaultModuleImports(t *testing.T) {
	source := parseComponentSource("config.ts", `
        import type Ignore from 'ignore'
        import Direct from '@nuxtjs/seo'
        import {type default as TypeOnly, default as Named, other as Other} from 'nuxt-seo-utils'
    `)
	for _, test := range []struct{ name, want string }{
		{"Ignore", ""}, {"Direct", "@nuxtjs/seo"}, {"TypeOnly", ""}, {"Named", "nuxt-seo-utils"}, {"Other", ""},
	} {
		if got, ok := importedDefaultModule(test.name, source); got != test.want || ok != (test.want != "") {
			t.Errorf("importedDefaultModule(%q) = %q, %v", test.name, got, ok)
		}
	}
}
