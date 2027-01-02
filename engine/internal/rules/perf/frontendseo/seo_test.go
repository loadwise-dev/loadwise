package frontendseo

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestNoindexDirectives(t *testing.T) {
	for _, test := range []struct {
		content string
		want    bool
	}{
		{"index,\ufeffNoINDEX\u00a0, follow", true}, {"NONE", true}, {"max-image-preview:none", false}, {"nofollow noindex", false}, {"\u0085none", false}, {"", false},
	} {
		if got := hasNoindexDirective(test.content); got != test.want {
			t.Errorf("%q: got %v", test.content, got)
		}
	}
}

func TestNextDocumentMetadata(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"export const metadata = { robots: {index: false} } as const", true},
		{"export const metadata = { robots: {index: false, ...{index: true}} }", false},
		{"export const metadata = { robots: {index: true, ...{index: false}} }", true},
		{"export const metadata = { robots: 'none', robots: 'index' }", false},
		{"export const metadata = { robots: 'none', ...{robots: 'index'} }", false},
		{"export const metadata = { robots: 'index', ...{robots: 'none'} }", true},
		{"export const metadata = { robots: 'none', ...{robots: 'index', title: 'Home'} }", true},
		{"export const metadata = { robots: 'max-image-preview:none' }", false},
		{"export const metadata = {openGraph: {title:'share'}}", false},
		{"export const metadata = {['title']:'computed'}", false},
		{"export const metadata = {...defaults}", true},
		{"export {generateMetadata} from './meta'", true},
		{"export * from './meta'", true},
		{"export function Page(){return <svg><title>icon</title></svg>}", false},
		{"export function Page(){return <><svg/><title/></>}", true},
	} {
		if got := describesDocument(parseComponentSource("/app/page.tsx", test.source)); got != test.want {
			t.Errorf("%q: got %v", test.source, got)
		}
	}
	for name, want := range map[string]core.ScriptKind{"head.TSX": core.ScriptKindTSX, "head.MTS": core.ScriptKindTS, "head.cts": core.ScriptKindTS, "head.js": core.ScriptKindJSX} {
		if got := scriptKind(name); got != want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestNextRobotsUsesEffectiveMetadata(t *testing.T) {
	for _, test := range []struct {
		properties string
		noindex    bool
	}{
		{"robots: 'none', robots: 'index'", false},
		{"robots: 'none', ...{robots: 'index'}", false},
		{"robots: 'index', ...{robots: 'noindex'}", true},
		{"robots: 'none', ...overrides", false},
		{"...defaults, robots: 'none'", true},
		{"robots: {index: false, ...{index: true}}", false},
		{"robots: {index: true, ...{index: false}}", true},
		{"robots: {index: false, ...overrides}", false},
		{"robots: {...defaults, index: false}", true},
	} {
		file := parseComponentSource("/app/layout.tsx", "export const metadata = {"+test.properties+"}")
		if got := metadataRobots(file) != nil; got != test.noindex {
			t.Errorf("%q: got noindex %v, want %v", test.properties, got, test.noindex)
		}
	}
}

func TestRobotsMetaTagsInDocumentOrder(t *testing.T) {
	file := parseComponentSource("/app/layout.tsx", `
 const head = <>
 <meta name="robots" content="noindex" />
 {enabled && <meta name="robots" content="none" />}
 <meta name={'GoOgLeBoT'} content={'nofollow, NONE'}></meta>
 </>`)
	tags := sitewideNoindexRobotsMetaTags(file)
	if len(tags) != 2 || tags[0].Pos() >= tags[1].Pos() || !ast.IsJsxOpeningElement(tags[1]) {
		t.Fatalf("unconditional tags: %v", tags)
	}
}

func TestNuxtRobotsProductionOverrides(t *testing.T) {
	for _, test := range []struct {
		overrides string
		want      bool
	}{
		{"$production:{site:{indexable:true}}", true},
		{"$production:{site:{indexable:true}},$env:{production:{site:{indexable:false}}}", false},
		{"$production:{site:{indexable:true}},$env:{production:dynamic}", false},
		{"envName:'', $env:{'':{site:{indexable:true}}}", true},
		{"envName:'preview',$preview:{site:{indexable:true}}", true},
	} {
		config := configObject(parseComponentSource("/nuxt.config.ts", "export default defineNuxtConfig({"+test.overrides+"})"))
		if got := overriddenInProduction(config, []string{"site", "indexable"}); got != test.want {
			t.Errorf("%q: got %v", test.overrides, got)
		}
	}
}

func TestNuxtSitewideNoindexOrder(t *testing.T) {
	file := parseComponentSource("/site/nuxt.config.ts", `export default {
 modules:[['@nuxtjs/seo',{}]],
 site:{indexable:false},
 routeRules:{'/**':{robots:'none'}},
 app:{head:{meta:[
 {name:'googlebot',content:'noindex'}, {name:'robots',content:'max-image-preview:none'},
 {name:'robots',content:'none'}
 ]}}
 }`)
	fileSystem := vfstest.FromMap(map[string]string{"/site/package.json": `{"dependencies":{"nuxt":"4","@nuxtjs/seo":"1"}}`}, true)
	context := rule.NewContext(&rule.Scan{FS: fileSystem, CurrentDirectory: "/site"}, nil, file, "perf")
	var reports []string
	context.Reporter = func(context *rule.Context, reported rule.Report) {
		node, id, reason := reported.Node, reported.RuleID, reported.ContextualReason
		if id != nuxtSitewideNoindexRuleID || reason == "" {
			t.Errorf("unexpected report %q (%q)", id, reason)
		}
		reports = append(reports, context.NodeText(node))
	}
	CheckNuxtSitewideNoindex(file, context)
	want := []string{"{name:'googlebot',content:'noindex'}", "{name:'robots',content:'none'}", "'none'", "false"}
	if !slices.Equal(reports, want) {
		t.Errorf("reports %q, want %q", reports, want)
	}
}

func TestNuxtSetupRangesUseUTF16(t *testing.T) {
	const before = "😀<script>setup()</script><SCRIPT SETUP>"
	const code = "const city='القاهرة';"
	const between = "</SCRIPT><script setup>"
	const source = before + code + between + "😀"
	fileSystem := vfstest.FromMap(map[string]string{"/page.vue": source}, true)
	spans := setupRanges(fileSystem, "/page.vue")
	want := [][2]int{{tsx.UTF16Len(before), tsx.UTF16Len(before + code)}, {tsx.UTF16Len(before + code + between), tsx.UTF16Len(source)}}
	if !slices.Equal(spans, want) {
		t.Errorf("got %v, want %v", spans, want)
	}
}

func TestNuxtBlockingOptionsAndInitializerWrites(t *testing.T) {
	for _, test := range []struct {
		options string
		want    bool
	}{
		{"{server:true, immediate:(true), lazy:false}", true},
		{"{lazy:true}", false}, {"{server}", false}, {"{[flag]:false}", false}, {"{...options}", false}, {"{key:dynamic}", true},
	} {
		source := parseComponentSource("/page.ts", "const post=await useFetch('/a',"+test.options+")")
		call := awaitedExpression(source.Statements.Nodes[0])
		if got := blocksOnServer(call); got != test.want {
			t.Errorf("%s: got %v", test.options, got)
		}
	}
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"let next=(id=post.value.id)", true}, {"let next=count++", true}, {"let next=--count", true}, {"const next=post.value.id===id", false}, {"let next", false},
	} {
		file := parseComponentSource("/page.ts", test.source)
		if got := writesInInitializer(file.Statements.Nodes[0]); got != test.want {
			t.Errorf("%q: got %v", test.source, got)
		}
	}
}
