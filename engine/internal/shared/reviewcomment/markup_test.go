package reviewcomment

import (
	"fmt"
	"strings"
	"testing"
)

func TestMarkupLines(t *testing.T) {
	const review = "<!-- loadwise-reviewed ab-c -- why  so -->"
	for _, test := range []struct{ name, text, want string }{
		{"above", review + "\n<img>", "1: [1 2] (why  so)"},
		{"above with CRLF", "<p>\r\n  " + review + "\r\n<img>\r\n<img>", "2: [2 3] (why  so)"},
		{"after an element", "<img> " + review + "\n<img>", "1: [1] (why  so)"},
		{"multi-line", "<!--\nloadwise-reviewed ab-c -- why -->\n<img>", ""},
		{"text", "<p>loadwise-reviewed ab-c -- why --></p>\n<img>", ""},
	} {
		var found []string
		for _, comment := range OnlyDirectives(InMarkup(test.text)) {
			var lines []int
			for line := range 9 {
				if comment.Dismisses(line) {
					lines = append(lines, line)
				}
			}
			found = append(found, fmt.Sprintf("%d: %v (%s)", comment.Line, lines, comment.Reason))
		}
		if got := strings.Join(found, "; "); got != test.want {
			t.Errorf("%s: got %q, want %q", test.name, got, test.want)
		}
	}
}

func TestComponentScripts(t *testing.T) {
	const text = "<script setup lang=\"ts\">\n// loadwise-reviewed ab-c -- why\nwork()\n</script>\n<template>\n// loadwise-reviewed ab-c -- text\n<!-- loadwise-reviewed ab-d -- why -->\n<img>\n</template>\n"
	comments := OnlyDirectives(InMarkupFile("Card.vue", text))
	if len(comments) != 2 || Covering(comments, 3, "ab-c") == nil || Covering(comments, 7, "ab-c") != nil || Covering(comments, 8, "ab-d") == nil {
		t.Errorf("comments %+v", comments)
	}
	inScript := ScriptLines("Card.vue", text)
	if !inScript(3) || inScript(1) || inScript(8) || inScript(99) || ScriptLines("page.html", text)(3) {
		t.Error("only the code of a component's script is a script line")
	}
}
