package corerules_test

import "testing"

func TestEmptyLabelsOnCompleteHtmlPages(t *testing.T) {
	const page = "/app/index.html"
	const ruleID = "a11y-missing-form-label"
	const field = `<input id="email">`
	const empty = `<label for="email"><!-- Email --></label>`
	const named = `<label for="email">Email</label>`
	for _, example := range []struct {
		body string
		want int
	}{
		{`<label for="email"></label>` + field, 1},
		{`<label for="email">   </label>` + field, 1},
		{empty + field, 1},
		{`<label for="x"></label><input id="y" style="color:red">`, 1},
		{empty + `<input id="email" style="color:red">`, 1},
		{empty + named + `<input id="email" style="color:red">`, 0},
		{empty + `<input id="email" style="display:none">`, 0},
		{empty + `<input id="other" hidden>`, 0},
		{`<label for="email"> &#32;<!-- Email --> &nbsp;</label>` + field, 1},
		{`<label><!-- Email --><input></label>`, 1},
		{`<label for="email">` + field + `</label>`, 1},
		{empty + field + named, 0},
		{named + empty + field, 0},
		{`<label for="email"><img src="email.png" alt="Email"></label>` + field, 0},
		{`<label for="email" aria-label="Email"></label>` + field, 0},
		{`<label for="email">Email<!-- optional --></label>` + field, 0},
		{`<label for="email">&amp;nbsp;</label>` + field, 0},
		{`<label><input> Email</label>`, 0},
		{`<label for="email">{{ label }}</label>` + field, 0},
		{`<label for="email" data-bind="text: label"></label>` + field, 0},
		{empty + field + `<script>document.querySelector("label").textContent = "Email"</script>`, 0},
		{`<style>label::before { content: "Email" }</style>` + empty + field, 0},
	} {
		source := "<html><body>" + example.body + "</body></html>"
		if got := countFindings(map[string]string{page: source}, page, ruleID); got != example.want {
			t.Errorf("%q: got %d findings, want %d", example.body, got, example.want)
		}
	}
}

func TestEmptyLabelsOutsideCompleteHtml(t *testing.T) {
	const markup = `<label for="email"></label><input id="email">`
	for page, source := range map[string]string{
		"/app/part.html":           markup,
		"/app/page.component.html": `<html><body><label for="email" [textContent]="label"></label><input id="email"></body></html>`,
		"/app/Page.tsx":            `const Page = () => <label>{label}<input /></label>`,
	} {
		if got := countFindings(map[string]string{page: source}, page, "a11y-missing-form-label"); got != 0 {
			t.Errorf("%s: got %d findings, want none", page, got)
		}
	}
}
