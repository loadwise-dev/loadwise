package analysismodule

import (
	"strings"
	"testing"
	"time"
)

func TestManyExamplesOfOnePage(t *testing.T) {
	text := strings.Repeat("```js\nimport List from '@site/src/orders/list';\n```\n", 15_000)
	document := &mentionDocument{text: text}
	started := time.Now()
	for position := 0; ; {
		found := strings.Index(text[position:], "@site/")
		if found < 0 {
			break
		}
		position += found + 1
		if !document.inExample(position) {
			t.Fatalf("an import in a fence at %d counts", position)
		}
	}
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Errorf("15000 imports took %v", elapsed)
	}
}

func TestWhichTextOfAPageIsAnExample(t *testing.T) {
	const mention = "import x from '@site/src/x';\n"
	for text, want := range map[string]bool{
		mention: false,
		"````md\n```js\n```\n" + mention + "````\n":  true,
		"````md\n```js\n````\n" + mention:            false,
		"~~~\n```\n" + mention + "~~~\n":             true,
		"~~~\n```\n~~~\n" + mention:                  false,
		"```\n``` not a close\n" + mention + "```\n": true,
		"```x```\n" + mention:                        false,
		"Write `<!--` to start.\n" + mention:         false,
		"```\n<!--\n```\n" + mention:                 false,
		"<!--\n" + mention + "-->\n":                 true,
		"<!-- a --> <!--\n" + mention:                true,
		"<!--\n```\n-->\n" + mention:                 false,
	} {
		document := &mentionDocument{text: text}
		if got := document.inExample(strings.Index(text, "@site/")); got != want {
			t.Errorf("%q: example = %v, want %v", text, got, want)
		}
	}
}
