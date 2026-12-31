package template

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// The goldens in testdata were produced by running the original TypeScript accessibility implementation on the same
// samples.

type parserSample struct {
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Dialect string `json:"dialect"`
	Observe bool   `json:"observe"`
	Start   int    `json:"start"`
	Text    string `json:"text"`
}

type helperSamples struct {
	Jinja       []string    `json:"jinja"`
	Decode      []string    `json:"decode"`
	Bindings    []string    `json:"bindings"`
	VueScope    [][2]string `json:"vueScope"`
	SvelteScope [][2]string `json:"svelteScope"`
	Lang        []string    `json:"lang"`
	AttrNames   []string    `json:"attrNames"`
	Roles       []string    `json:"roles"`
	Braces      [][2]any    `json:"braces"`
}

func readTestdata(t *testing.T, name string, target any) {
	t.Helper()
	content, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(content, target); err != nil {
		t.Fatal(err)
	}
}

func normalizeJSON(t *testing.T, value any) any {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var decoded any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded
}

func setValues(set *jskit.Set[string]) []string {
	if set == nil {
		return nil
	}
	return append([]string{}, set.Values()...)
}

func dumpAttribute(attribute *MarkupAttribute) map[string]any {
	value := map[string]any{"kind": string(attribute.Value.Kind)}
	if attribute.Value.Kind == MarkupValueStatic {
		value["text"] = attribute.Value.Text
	} else {
		value["boundField"] = attribute.Value.BoundField
		value["valueField"] = attribute.Value.ValueField
		value["focusTarget"] = attribute.Value.FocusTarget
	}
	return map[string]any{
		"name": attribute.Name, "value": value, "nonActivating": attribute.NonActivating,
		"preventsDefault": attribute.PreventsDefault, "twoWayBinding": attribute.TwoWayBinding,
		"line": attribute.Line, "column": attribute.Column,
	}
}

func dumpElement(element *MarkupElement) map[string]any {
	attributes := []any{}
	for _, attribute := range element.Attributes {
		attributes = append(attributes, dumpAttribute(attribute))
	}
	children := []any{}
	for _, child := range element.Children {
		children = append(children, dumpElement(child))
	}
	var staticText any
	if element.StaticText != nil {
		staticText = *element.StaticText
	}
	var scopedNames any
	if element.ScopedNames != nil {
		scopedNames = setValues(element.ScopedNames)
	}
	return map[string]any{
		"tagName": element.TagName, "isIntrinsic": element.IsIntrinsic, "attributes": attributes,
		"hasSpreadAttributes": element.HasSpreadAttributes, "staticText": staticText,
		"hasOnlyElementChildren": element.HasOnlyElementChildren, "isConditional": element.IsConditional,
		"rendersAsWritten": element.RendersAsWritten, "vuePre": element.VuePre, "scopedNames": scopedNames,
		"children": children, "line": element.Line, "column": element.Column,
	}
}

func dumpDocument(document *MarkupDocument) map[string]any {
	roots := []any{}
	for _, root := range document.Roots {
		roots = append(roots, dumpElement(root))
	}
	var scopedDisplay any
	if document.ScopedDisplay != nil {
		scopedDisplay = map[string]any{
			"hidden": setValues(document.ScopedDisplay.Hidden), "overrides": setValues(document.ScopedDisplay.Overrides),
		}
	}
	return map[string]any{
		"file": document.File, "standaloneHtml": document.StandaloneHtml, "componentStyles": document.ComponentStyles,
		"scopedDisplay": scopedDisplay, "roots": roots,
	}
}

func jsonString(value any) any {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

func recordingObservers(events *[]string) *TemplateObservers {
	record := func(kind string, payload any) {
		encoded, _ := json.Marshal(payload)
		*events = append(*events, kind+" "+string(encoded))
	}
	return &TemplateObservers{
		RawHtml: func(binding RawHtmlBinding) {
			var expression any
			if binding.Expression != nil {
				expression = *binding.Expression
			}
			scopes := [][]string{}
			for _, scope := range binding.Scopes {
				scopes = append(scopes, setValues(scope))
			}
			record("rawHtml", []any{expression, binding.Line, binding.Column, scopes})
		},
		Script: func(source string, attributes []*MarkupAttribute, start int, end int) {
			names := []string{}
			for _, attribute := range attributes {
				names = append(names, attribute.Name)
			}
			record("script", []any{source, names, start, end})
		},
		Attribute: func(name string, start int, end int, tagName string) {
			record("attribute", []any{name, start, end, tagName})
		},
		SvelteTag: func(tag SvelteTag) {
			record("svelteTag", []any{tag.Content, tag.Start, tag.End})
		},
		VueLoopScope: func(element *MarkupElement, ancestors []*jskit.Set[string]) {
			scopes := [][]string{}
			for _, scope := range ancestors {
				scopes = append(scopes, setValues(scope))
			}
			record("vueLoop", []any{element.TagName, scopes})
		},
	}
}

// canonicalEvent re-encodes the JSON payload of an event line, so that the escaping of `<` and `&` by Go does not
// matter.
func canonicalEvent(t *testing.T, line string) string {
	t.Helper()
	kind, payload, _ := strings.Cut(line, " ")
	var decoded any
	if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
		t.Fatalf("event %q: %v", line, err)
	}
	encoded, _ := json.Marshal(decoded)
	return kind + " " + string(encoded)
}

func runSample(sample parserSample) (result any, events []string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			switch recovered.(type) {
			case *TemplateNestingLimitError:
				result = "throw TemplateNestingLimitError"
			case *TemplateBraceBudgetError:
				result = "throw TemplateBraceBudgetError"
			default:
				panic(recovered)
			}
		}
	}()
	var observers *TemplateObservers
	if sample.Observe {
		observers = recordingObservers(&events)
	}
	switch sample.Kind {
	case "template":
		return dumpDocument(TemplateDocument("f", sample.Text, TemplateDialect(sample.Dialect), &TemplateDocumentOptions{Observers: observers})), events
	case "vueBlock":
		return dumpDocument(VueBlockDocument("f", sample.Text, sample.Start, observers)), events
	default:
		return dumpDocument(MappedAngularDocument("f", sample.Text, func(offset int) LineColumn {
			return LineColumn{Line: 7, Column: offset + 1}
		})), events
	}
}

func TestTemplateParserMatchesTypeScript(t *testing.T) {
	var samples []parserSample
	readTestdata(t, "parser_samples.json", &samples)
	var golden struct {
		Documents []struct {
			Name   string   `json:"name"`
			Result any      `json:"result"`
			Events []string `json:"events"`
		} `json:"documents"`
	}
	readTestdata(t, "parser_golden.json", &golden)
	for index, sample := range samples {
		expected := golden.Documents[index]
		t.Run(sample.Name, func(t *testing.T) {
			result, events := runSample(sample)
			if !reflect.DeepEqual(normalizeJSON(t, result), expected.Result) {
				actual, _ := json.MarshalIndent(normalizeJSON(t, result), "", " ")
				want, _ := json.MarshalIndent(expected.Result, "", " ")
				t.Fatalf("document differs\ngot:\n%s\nwant:\n%s", firstDifference(string(actual), string(want)), "")
			}
			if len(events) != len(expected.Events) {
				t.Fatalf("events: got %d, want %d\n%v\n%v", len(events), len(expected.Events), events, expected.Events)
			}
			for position := range events {
				if canonicalEvent(t, events[position]) != canonicalEvent(t, expected.Events[position]) {
					t.Fatalf("event %d: got %s, want %s", position, events[position], expected.Events[position])
				}
			}
		})
	}
}

// firstDifference shows the first differing line of two indented documents with a few lines around it.
func firstDifference(actual string, want string) string {
	actualLines := strings.Split(actual, "\n")
	wantLines := strings.Split(want, "\n")
	for index := 0; index < len(actualLines) && index < len(wantLines); index++ {
		if actualLines[index] != wantLines[index] {
			from := max(0, index-8)
			return strings.Join(actualLines[from:min(len(actualLines), index+4)], "\n") + "\n--- want:\n" + strings.Join(wantLines[from:min(len(wantLines), index+4)], "\n")
		}
	}
	return "length differs"
}

func nullable(value string, ok bool) any {
	if !ok {
		return nil
	}
	return value
}

func nonNil(names []string) []string {
	if names == nil {
		return []string{}
	}
	return names
}

func TestHelpersMatchTypeScript(t *testing.T) {
	var samples helperSamples
	readTestdata(t, "helper_samples.json", &samples)
	var golden struct {
		Jinja        []any      `json:"jinja"`
		Decode       []string   `json:"decode"`
		VueExpr      []any      `json:"vueExpr"`
		BindingNames [][]string `json:"bindingNames"`
		VueScope     [][]string `json:"vueScope"`
		SvelteScope  [][]string `json:"svelteScope"`
		Lang         []bool     `json:"lang"`
		AttrNames    []any      `json:"attrNames"`
		Roles        []any      `json:"roles"`
		Braces       []any      `json:"braces"`
	}
	readTestdata(t, "parser_golden.json", &golden)

	for index, text := range samples.Jinja {
		masked, ok := MaskJinja(text)
		if !reflect.DeepEqual(nullable(masked, ok), golden.Jinja[index]) {
			t.Errorf("maskJinja(%q) = %q (%v), want %v", text, masked, ok, golden.Jinja[index])
		}
	}
	for index, text := range samples.Decode {
		if got := DecodeCharacterReferences(text, nil); got != golden.Decode[index] {
			t.Errorf("decodeCharacterReferences(%q) = %q, want %q", text, got, golden.Decode[index])
		}
		decoded, complete := DecodeVueExpression(text)
		if !reflect.DeepEqual(nullable(decoded, complete), golden.VueExpr[index]) {
			t.Errorf("decodeVueExpression(%q) = %q (%v), want %v", text, decoded, complete, golden.VueExpr[index])
		}
	}
	for index, text := range samples.Bindings {
		if got := nonNil(bindingNames(text)); !reflect.DeepEqual(got, nonNil(golden.BindingNames[index])) {
			t.Errorf("bindingNames(%q) = %v, want %v", text, got, golden.BindingNames[index])
		}
	}
	for index, pair := range samples.VueScope {
		if got := nonNil(vueScopeNames(pair[0], pair[1])); !reflect.DeepEqual(got, nonNil(golden.VueScope[index])) {
			t.Errorf("vueScopeNames(%q, %q) = %v, want %v", pair[0], pair[1], got, golden.VueScope[index])
		}
	}
	for index, pair := range samples.SvelteScope {
		if got := nonNil(svelteScopeNames(pair[0], pair[1])); !reflect.DeepEqual(got, nonNil(golden.SvelteScope[index])) {
			t.Errorf("svelteScopeNames(%q, %q) = %v, want %v", pair[0], pair[1], got, golden.SvelteScope[index])
		}
	}
	for index, tag := range samples.Lang {
		if got := WellFormedLanguageTag(tag); got != golden.Lang[index] {
			t.Errorf("wellFormedLanguageTag(%q) = %v, want %v", tag, got, golden.Lang[index])
		}
	}
	for index, name := range samples.AttrNames {
		closest, ok := ClosestAttributeName(name)
		if !reflect.DeepEqual(nullable(closest, ok), golden.AttrNames[index]) {
			t.Errorf("closestAttributeName(%q) = %q (%v), want %v", name, closest, ok, golden.AttrNames[index])
		}
	}
	for index, role := range samples.Roles {
		suggested, ok := SuggestedRoleName(role)
		if !reflect.DeepEqual(nullable(suggested, ok), golden.Roles[index]) {
			t.Errorf("suggestedRoleName(%q) = %q (%v), want %v", role, suggested, ok, golden.Roles[index])
		}
	}
	for index, pair := range samples.Braces {
		text := pair[0].(string)
		var got any
		func() {
			defer func() {
				if recovered := recover(); recovered != nil {
					if _, isBudget := recovered.(*TemplateBraceBudgetError); !isBudget {
						panic(recovered)
					}
					got = "throw TemplateBraceBudgetError"
				}
			}()
			got = float64(SvelteBraceEnd(text, int(pair[1].(float64)), len(text), nil))
		}()
		if !reflect.DeepEqual(got, golden.Braces[index]) {
			t.Errorf("svelteBraceEnd(%q) = %v, want %v", text, got, golden.Braces[index])
		}
	}
}

func TestWin32Paths(t *testing.T) {
	// Values of node:path win32 for the same inputs.
	cases := map[string][2]string{
		"./foo.html":      {"foo.html", "."},
		"foo/bar.html":    {"foo\\bar.html", "foo"},
		"../a.html":       {"..\\a.html", ".."},
		"a/./b/../c.html": {"a\\c.html", "a"},
		"C:\\x\\y.html":   {"C:\\x\\y.html", "C:\\x"},
		"":                {".", "."},
		"/a.html":         {"\\a.html", "\\"},
	}
	for input, want := range cases {
		normalized := win32Normalize(input)
		if normalized != want[0] || win32Dirname(normalized) != want[1] {
			t.Errorf("win32 %q: normalize %q dirname %q, want %q %q", input, normalized, win32Dirname(normalized), want[0], want[1])
		}
	}
}
