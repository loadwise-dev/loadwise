package corerules_test

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestControlOfAHiddenForm(t *testing.T) {
	const page = "/app/src/html.tsx"
	const stub = `export default () => <body><form name="contact" hidden><textarea name="message"></textarea></form></body>`
	checkEvidence(t, "a11y-missing-form-label", []evidenceExample{
		{"netlify stub", page, stub, true},
		{"fields written by a map", page, strings.Replace(stub, `<textarea name="message"></textarea>`, `{keys.map((key) => <textarea key={key} name={key} />)}`, 1), true},
		{"shown form", page, strings.Replace(stub, " hidden>", ">", 1), false},
		{"computed hidden", page, strings.Replace(stub, " hidden>", " hidden={closed}>", 1), false},
		{"class may override", page, strings.Replace(stub, " hidden>", ` hidden className="open">`, 1), false},
		{"spread attributes", page, strings.Replace(stub, " hidden>", " hidden {...rest}>", 1), false},
		{"has a button", page, strings.Replace(stub, "</form>", "<button>Send</button></form>", 1), false},
		{"has a component", page, strings.Replace(stub, "</form>", "<SendButton /></form>", 1), false},
		{"property reveals it", page, stub + "\nexport const open = (form) => { form.hidden = false }", false},
		{"script removes the attribute", page, stub + "\nexport const open = (form) => form.removeAttribute('hidden')", false},
		{"hidden panel that is no form", page, strings.ReplaceAll(stub, "form", "div"), false},
	})
}

func TestLargeHiddenForm(t *testing.T) {
	const page = "/app/src/post.component.html"
	source := "<form hidden>" + strings.Repeat(fmt.Sprintf("<textarea name=%q />\n", "field"), 6000) + "</form>"
	started := time.Now()
	countFindings(map[string]string{page: source}, page, "a11y-missing-form-label")
	if elapsed := time.Since(started); elapsed > 10*time.Second {
		t.Errorf("scanning a large hidden form took %s", elapsed)
	}
}
