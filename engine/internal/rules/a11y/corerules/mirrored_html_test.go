package corerules

import (
	"strings"
	"testing"
)

func TestMirroredHtml(t *testing.T) {
	const boundary = `<!-- Mirrored from example.org/guides/start.html by HTTrack Website Copier/3.x [XR&CO'2014], Sun, 26 Nov 2017 01:13:57 GMT -->`
	const open = "<!-- licence --><!DOCTYPE html><html>\n" + boundary + "\n<head><title>Guide</title></head>"
	const body = "<body><h1>Overview</h1><h3>Details</h3></body>"
	const end = boundary + "</html>"
	const templateBody = `<body>{% if signed_in %}<button tabindex="2">{{ account.name }}</button>{% endif %}</body>`
	if reasons := reasonsOf("a11y-positive-tabindex", open+templateBody+end); len(reasons) != 1 || reasons[0] != "" {
		t.Errorf("server-rendered button must remain visible, got %q", reasons)
	}
	for _, notice := range []string{"Modified by our team for billing", "Local changes", "Adapted for our site", "CUSTOMIZED HERE"} {
		custom := open + "<body><!-- " + notice + ` --><button tabindex="2">Pay</button></body>` + end
		if reasons := reasonsOf("a11y-positive-tabindex", custom); len(reasons) != 1 || reasons[0] != "" {
			t.Errorf("%s: locally edited button must remain visible, got %q", notice, reasons)
		}
	}
	for _, sample := range []struct {
		name, page string
		mirrored   bool
	}{
		{"both markers", open + body + strings.Replace(end, "13:57", "14:02", 1), true},
		{"only opening", open + body + "</html>", false},
		{"only closing", "<html>" + body + end, false},
		{"different URL", open + body + strings.Replace(end, "start.html", "help.html", 1), false},
		{"quoted example", "<html><body><script>const page = '" + open + body + end + "'</script><h1>Title</h1><h3>Help</h3></body></html>", false},
		{"inside body", "<html><body>" + boundary + "<h1>Title</h1><h3>Help</h3>" + boundary + "</body></html>", false},
	} {
		for _, rule := range []string{"a11y-html-missing-lang", "a11y-heading-level-skipped"} {
			reasons := reasonsOf(rule, sample.page)
			if len(reasons) != 1 || strings.Contains(reasons[0], "HTTrack") != sample.mirrored {
				t.Errorf("%s %s: reasons %q, want mirror=%v", sample.name, rule, reasons, sample.mirrored)
			}
		}
	}
}
