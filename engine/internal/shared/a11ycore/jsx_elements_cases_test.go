package a11ycore

import (
	"encoding/json"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

// testdata/jsx_elements_cases.json holds the sources of test/accessibility/jsx-elements.test.ts with the element
// trees the TypeScript jsxDocument built from them, one line for each element and attribute.
func TestJSXElementsMatchTheTypeScriptTrees(t *testing.T) {
	data, err := os.ReadFile("testdata/jsx_elements_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Source   string
		Elements []string
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, testCase := range cases {
		project := testprogram.New(t, map[string]string{"App.tsx": testCase.Source})
		lines := []string{}
		for _, element := range jsxDocument(project.File(t, "App.tsx"), "src/App.tsx", nil, nil).Roots {
			lines = renderElement(element, 0, lines)
		}
		if !slices.Equal(lines, testCase.Elements) {
			t.Errorf("%s:\ngot  %q\nwant %q", testCase.Source, lines, testCase.Elements)
		}
	}
}

func renderElement(element *template.MarkupElement, depth int, lines []string) []string {
	indent := strings.Repeat("  ", depth)
	flags := []string{}
	for _, flag := range []struct {
		name string
		set  bool
	}{
		{"isIntrinsic", element.IsIntrinsic},
		{"hasSpreadAttributes", element.HasSpreadAttributes},
		{"isConditional", element.IsConditional},
		{"isNativePropValue", element.IsNativePropValue},
		{"rendersAsWritten", element.RendersAsWritten},
		{"hasOnlyElementChildren", element.HasOnlyElementChildren},
	} {
		if flag.set {
			flags = append(flags, flag.name)
		}
	}
	text := ""
	if element.StaticText != nil {
		text = " text=" + strconv.Quote(*element.StaticText)
	}
	lines = append(lines, indent+element.TagName+" "+lineColumn(element.Line, element.Column)+" "+strings.Join(flags, ",")+text)
	for _, attribute := range element.Attributes {
		value := string(attribute.Value.Kind)
		if attribute.Value.Kind == template.MarkupValueStatic {
			value = "static " + strconv.Quote(attribute.Value.Text)
		}
		lines = append(lines, indent+"@"+attribute.Name+" "+lineColumn(attribute.Line, attribute.Column)+" "+value)
	}
	for _, child := range element.Children {
		lines = renderElement(child, depth+1, lines)
	}
	return lines
}

func lineColumn(line, column int) string {
	return strconv.Itoa(line) + ":" + strconv.Itoa(column)
}
