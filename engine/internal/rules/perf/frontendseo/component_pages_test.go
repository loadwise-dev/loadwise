package frontendseo

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/evidencefrontendseo"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestComponentFileMarkup(t *testing.T) {
	const file = "/app/pages/index.svelte"
	fileSystem := vfstest.FromMap(map[string]string{
		"/package.json":     `{"dependencies":{"nuxt":"3"}}`,
		"/app/package.json": `{"peerDependencies":{"svelte":"5"}}`,
		file:                `😀<script lang=">">secret</script>α<!--hidden--!><style/>β<script>truncated`,
	}, true)
	if root, ok := packageRootOf(fileSystem, file); !ok || root != "/app" {
		t.Errorf("root %q, %v", root, ok)
	}
	if !packageDependsOn(fileSystem, file, "nuxt") || !packageDependsOn(fileSystem, file, "svelte") || packageDependsOn(fileSystem, file, "react") {
		t.Error("unexpected dependencies")
	}
	if got, ok := componentMarkup(fileSystem, file); !ok || got != "😀 α  β " {
		t.Errorf("markup %q, %v", got, ok)
	}
	if outcome := readTextOutcome(fileSystem, "/absent"); outcome.status != "missing" {
		t.Errorf("missing status %q", outcome.status)
	}
	if outcome := componentMarkupOutcome(fileSystem, "/app"); outcome.status != "unreadable" {
		t.Errorf("directory status %q", outcome.status)
	}
}

func TestComponentHeadAndTags(t *testing.T) {
	for markup, want := range map[string]bool{
		"<MySEO/>": true, "<MetaTags>": true, "<meta-tags/>": true, "<X.PageTitle/>": true,
		"<metadata>": false, "<TitleHeader/>": false, "<Head2/>": false,
	} {
		if got := rendersHeadComponent(markup); got != want {
			t.Errorf("rendersHeadComponent(%q) = %v", markup, got)
		}
	}
	if got := stripHtmlTags("α<scr<script>ipt>β<unfinished"); got != "αipt>β<unfinished" {
		t.Errorf("stripped %q", got)
	}
	if rawOpeningEnd(`<script a='>`, 1) != -1 {
		t.Error("unterminated opening quote")
	}
}

func TestComponentBindingReads(t *testing.T) {
	attributes := `<div @click="posts" v-on:click="posts" :data-label="'static'">{{ first }}</div><li v-if='second' />`
	if got := markupExpressions(attributes, "vue"); !slices.Equal(got, []string{" first ", "'static'", "second"}) {
		t.Errorf("Vue expression order %q", got)
	}
	if markupReads(attributes, "vue", "posts") || !markupReads(attributes, "vue", "second") {
		t.Error("only rendered Vue bindings should count")
	}
	names, reads := analyzeBinding("{[key]: alias = initial, nested: [, first]}, i = fallback")
	if !slices.Equal(names.Values(), []string{"alias", "first", "i"}) || !slices.Equal(reads, []string{"key", "initial", "fallback"}) {
		t.Errorf("names %q, reads %q", names.Values(), reads)
	}
	for _, test := range []struct {
		markup, name      string
		ignoreCount, want bool
	}{
		{"😀{#each values as items}{items}{:else}{items}{/each}", "items", false, true},
		{"{#each values as items}{items}{#each other as row}{row}{:else}{items}{/each}{/each}", "items", false, false},
		{"{#each values as row (getKey(items))}{row}{/each}", "items", false, true},
		{"{items?.length}", "items", true, false},
		{"{items?.length}", "items", false, true},
		{"{row.items} { 'items' } {{items: true}}", "items", false, false},
		{"{ $items.name }", "$items", false, true},
	} {
		if got := markupReads(test.markup, "svelte", test.name, test.ignoreCount); got != test.want {
			t.Errorf("markupReads(%q, %q, %v) = %v", test.markup, test.name, test.ignoreCount, got)
		}
	}
	if got := unshadowedVueMarkup(`😀<b v-for="(row, i) in rows"><b/>{{row}}</b>{{other}}`, "row"); got != "😀{{ rows }}{{other}}" {
		t.Errorf("Vue loop %q", got)
	}
	if got := unshadowedVueMarkup(`<li v-for='{id = items} of rows'/>`, "items"); got != `<li v-for='items, rows'/>` {
		t.Errorf("Vue destructuring %q", got)
	}
}

func TestComponentEventAttributes(t *testing.T) {
	const markup = `😀<div {...{onclick: () => x, label: y, ['onfocus']: action}} />`
	ranges := eventSpreadRanges(markup, strings.Index(markup, "{"), strings.LastIndex(markup, "}")+1, "div")
	var got []string
	for _, bounds := range ranges {
		got = append(got, markup[bounds[0]:bounds[1]])
	}
	if !slices.Equal(got, []string{"onclick: () => x", "['onfocus']: action"}) {
		t.Errorf("events %q", got)
	}
	if !isEventAttribute(":onClick", "vue", "X") || isEventAttribute("onclick", "svelte", "Button") || !isEventAttribute("onclick", "svelte", "svelte:window") {
		t.Error("unexpected event classification")
	}
}

func TestComponentSetupAndShadowing(t *testing.T) {
	source := parseComponentSource("state.ts", `items = rows; items = []; $: news = posts; export {};`)
	states := jskit.NewSet("items", "news")
	excludeSetupPopulated(states, source, func(node *ast.Node) *evidencefrontendseo.StateWriteResult {
		assignment := node.AsBinaryExpression()
		return &evidencefrontendseo.StateWriteResult{State: assignment.Left.Text(), Value: assignment.Right}
	})
	if !slices.Equal(states.Values(), []string{"items"}) {
		t.Errorf("states %v", states.Values())
	}
	if first := firstScriptStatement(source); first == nil || tsx.Text(source, first) != "items = rows;" {
		t.Error("unexpected first statement")
	}
	source = parseComponentSource("config.ts", `
        const config = {};
        function first({name: config}) { return config; }
        function second() { const [, config] = values; return config; }
        function third() { try {} catch(config) { return config; } }
        function fourth() { return config; }
    `)
	var shadowed []bool
	tsx.ForEachDescendant(source.AsNode(), func(node *ast.Node) {
		if ast.IsReturnStatement(node) {
			shadowed = append(shadowed, shadowsTopLevelName(node.Expression(), source))
		}
	})
	if !slices.Equal(shadowed, []bool{true, true, true, false}) {
		t.Errorf("shadowing %v", shadowed)
	}
}
