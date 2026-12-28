package frontendseo

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestPageRoutePath(t *testing.T) {
	for _, test := range []struct {
		segments []string
		want     string
	}{
		{[]string{"(حساب-٢)", "index"}, "/"},
		{[]string{"(news)", "posts", "[id]", "[[variant]]", "index"}, "/posts/*/*"},
		{[]string{"blog", "[...slug]"}, "/blog/**"},
		{[]string{"[[...parts]]"}, "/**"},
		{[]string{"(not.a.group)", "index", "leaf"}, "/(not.a.group)/index/leaf"},
	} {
		if got := pageRoutePath(test.segments); got != test.want {
			t.Errorf("pageRoutePath(%q) = %q, want %q", test.segments, got, test.want)
		}
	}
}

func TestRouteRuleSpecificity(t *testing.T) {
	for _, test := range []struct {
		pattern, route string
		want           int // -1 for no match
	}{
		{"/**", "/**", 0},
		{"/*", "/", 1},
		{"/*", "/**", -1},
		{"/*", "/a/b", -1},
		{"/😀", "/😀", 100_003},
		{"/docs/**", "/docs", 1_008},
		{"/docs/**", "/docs/**", 100_008},
		{"/docs/*", "/docs/one", 50_007},
		{"/docs/*", "/docs/", -1},
		{"/docs/*", "/docs/**", -1},
		{"/docs/more/**", "/docs", -1},
	} {
		got, matches := routeRuleSpecificity(test.pattern, test.route)
		if matches != (test.want >= 0) || (matches && got != test.want) {
			t.Errorf("routeRuleSpecificity(%q, %q) = %d, %t, want %d", test.pattern, test.route, got, matches, test.want)
		}
	}
}

func TestRouteRuleSsrSetting(t *testing.T) {
	for _, test := range []struct {
		config string
		want   ssrSetting
	}{
		{`{}`, ssrUnspecified},
		{`{routeRules: {'/**': {ssr:false}, '/a/**': {ssr:true}, '/a/b': {}}}`, ssrEnabled},
		{`{routeRules: {'/a/*': {ssr:false}, '/*/b': {ssr:true}}}`, ssrDisabled},
		{`{routeRules: {'/a/*': {ssr:false}, '/*/b': {ssr:true}, '/a/*': {ssr:true}}}`, ssrEnabled},
		{`{routeRules: {'/a/b': {ssr:false}}, $production: {routeRules: {'/a/b': {ssr:true}}}}`, ssrEnabled},
		{`{$production: {routeRules: {'/a/b': {ssr:true}}}, $env: {production: {routeRules: {'/a/b': {ssr:false}}}}}`, ssrDisabled},
		{`{routeRules: {'/**': dynamic, '/a/b': {ssr:true}}}`, ssrEnabled},
		{`{routeRules: {'/**': {ssr:false}, '/a/b': dynamic}}`, ssrUnknown},
		{`{routeRules: {'/a/b': {ssr:false}, ...other}}`, ssrUnknown},
		{`{routeRules: {'/a/b': {ssr: flag}}}`, ssrUnknown},
		{`{routeRules: {'/a/b': {ssr:false}}, $env: dynamic}`, ssrUnknown},
	} {
		source := parseComponentSource("/nuxt.config.ts", "("+test.config+")")
		config := sharedmisc.UnwrapExpression(source.Statements.Nodes[0].Expression())
		layers := routeRuleLayers(config, nil, source)
		if got := routeRuleSsrSetting(layers, "/a/b", source); got != test.want {
			t.Errorf("%s: got %q, want %q", test.config, got, test.want)
		}
	}
}

func TestConfigMayOverrideRouteRendering(t *testing.T) {
	for _, test := range []struct {
		config string
		want   bool
	}{
		{`{modules: [], $production: {}, $env: {}}`, false},
		{`{modules: ['seo']}`, true},
		{`{modules: allModules}`, true},
		{`{...extra}`, true},
		{`{$test: {}}`, true},
		{`{router: {}}`, true},
	} {
		source := parseComponentSource("/nuxt.config.ts", "("+test.config+")")
		config := sharedmisc.UnwrapExpression(source.Statements.Nodes[0].Expression())
		if got := configMayOverrideRouteRendering(config); got != test.want {
			t.Errorf("configMayOverrideRouteRendering(%s) = %t, want %t", test.config, got, test.want)
		}
	}
}

func TestLeafPageRoute(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/pages/blog/deep/child.VUE":  "",
		"/pages/docs/-draft.vue":      "",
		"/pages/docs/.old/page.vue":   "",
		"/pages/docs/index/child.vue": "",
	}, true)
	source := parseComponentSource("/page.ts", "")
	for _, test := range []struct {
		segments []string
		want     string
	}{
		{[]string{"blog"}, ""},
		{[]string{"docs", "index"}, "/docs"},
		{[]string{"(group)", "記事", "[[...slug]]"}, "/記事/**"},
		{[]string{"[id]"}, "/*"},
		{[]string{"some.server"}, ""},
		{[]string{"..", "index"}, ""},
		{[]string{"[foo+bar]"}, ""},
	} {
		if got := leafPageRoute(fileSystem, "/pages", test.segments, source, nil); got != test.want {
			t.Errorf("leafPageRoute(%q) = %q, want %q", test.segments, got, test.want)
		}
	}
}
