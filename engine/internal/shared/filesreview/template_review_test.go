package filesreview

import "testing"

func TestTemplateReviewComments(t *testing.T) {
	const markup = "<!-- loadwise-reviewed sample -- sanitized -->\n<p></p>\n<p></p>"
	const slashes = "// loadwise-reviewed sample -- sanitized\np!= body\np!= body"
	const component = "<script>\n" + slashes + "\n</script>\n" + markup
	for _, test := range []struct {
		file, text string
		line       int
		want       bool
	}{
		{"src/card.vue", component, 3, true},
		{"src/card.vue", component, 4, false},
		{"src/card.vue", component, 7, true},
		{"src/card.vue", component, 8, false},
		{"src/card.vue", "<template>\n" + slashes + "\n</template>", 3, false},
		{"views/page.ejs", markup, 2, true},
		{"views/page.ejs", slashes, 2, false},
		{"views/page.pug", slashes, 2, true},
		{"views/page.pug", slashes, 3, false},
		{"notes.txt", markup, 2, false},
	} {
		if got := FileReviewReason(test.file, test.text)(test.line, "sample") != nil; got != test.want {
			t.Errorf("%s line %d: reviewed %v, want %v", test.file, test.line, got, test.want)
		}
	}
}
