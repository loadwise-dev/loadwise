package template

import (
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

// The samples are every document the TypeScript template tests parsed, with the document the TypeScript read from it.
func TestTemplateDocumentsEqualTypescriptTests(t *testing.T) {
	var samples []struct {
		Name    string `json:"name"`
		Dialect string `json:"dialect"`
		Text    string `json:"text"`
		Start   int    `json:"start"`
		End     int    `json:"end"`
		Result  any    `json:"result"`
	}
	readTestdata(t, "typescript_test_samples.json", &samples)
	for _, sample := range samples {
		t.Run(sample.Name, func(t *testing.T) {
			options := &TemplateDocumentOptions{Start: sample.Start, End: &sample.End}
			document := TemplateDocument("f", sample.Text, TemplateDialect(sample.Dialect), options)
			if actual := normalizeJSON(t, dumpDocument(document)); !reflect.DeepEqual(actual, sample.Result) {
				t.Errorf("document of %q differs: %v, want %v", sample.Text, actual, sample.Result)
			}
		})
	}
}

func TestUnmatchedBracesAndAngularBlocksAreReadSoon(t *testing.T) {
	for _, hostile := range []struct {
		dialect TemplateDialect
		text    string
	}{
		{"svelte", "<p>" + jsretest.Hostile("{ ") + "</p>"},
		{"html", "<p>" + jsretest.Hostile("{{ x ") + "</p>"},
		{"angular", `<img src="a.png">` + strings.Repeat("@if(\n", 64_000)},
	} {
		jsretest.FinishesSoon(t, func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					if _, budget := recovered.(*TemplateBraceBudgetError); !budget {
						panic(recovered)
					}
				}
			}()
			TemplateDocument("f", hostile.text, hostile.dialect, nil)
		})
	}
}

func TestBindingNamesOfGenericAnnotationsAndCompactVueLoops(t *testing.T) {
	cases := []struct{ got, want []string }{
		{svelteScopeNames("each", "items) as item"), []string{"item"}},
		{bindingNames("value: Item = fallback"), []string{"value"}},
		{svelteScopeNames("each", "items as item: Map<string, Value>, index (item.id)"), []string{"item", "index"}},
		{svelteScopeNames("snippet", "panel<T extends Item>(item: T, {id}: Row)"), []string{"item", "id"}},
		{vueScopeNames("v-for", "(item,i)in items"), []string{"item", "i"}},
		{vueScopeNames("v-for", "(item = 'a in b', i) in items"), []string{"item", "i"}},
		{vueScopeNames("v-for", "({value = 'a of b', other}, i) of items"), []string{"value", "other", "i"}},
	}
	for index, test := range cases {
		if !reflect.DeepEqual(test.got, test.want) {
			t.Errorf("case %d: %v, want %v", index, test.got, test.want)
		}
	}
}

func TestUnquotedValuesKeepTheFinalSlashAndAngularStyleBindingsStayDynamic(t *testing.T) {
	link := TemplateDocument("index.html", "<a href=/docs/>Docs</a>", "html", nil).Roots[0].Attributes[0]
	if link.Value.Kind != MarkupValueStatic || link.Value.Text != "/docs/" {
		t.Errorf("href = %+v", link.Value)
	}
	panel := TemplateDocument("panel.component.html", `<div [style.visibility]="mode"></div>`, "angular", nil).Roots[0].Attributes[0]
	if panel.Name != "style" || panel.Value.Kind != MarkupValueDynamic {
		t.Errorf("style binding = %s %+v", panel.Name, panel.Value)
	}
}
