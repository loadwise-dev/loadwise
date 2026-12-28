package corerules_test

import (
	"strings"
	"testing"
)

func TestElementHiddenByAnImportedStylesheet(t *testing.T) {
	const page, rule = "/app/src/SearchBar.tsx", "a11y-button-missing-name"
	const source = "import './SearchBar.scss';\nexport const SearchBar = ({ find }) => (\n  <form className=\"search\" onSubmit={find}><div><button type=\"submit\" className=\"go\" /></div></form>\n);\n"
	const styles = ".search {\n  .field { display: block; }\n  // only for Enter\n  .go { display: none; }\n}\n"
	for name, example := range map[string]struct {
		source, styles string
		contextual     bool
	}{
		"nested rule":                  {source, styles, true},
		"plain rule":                   {source, ".go { display: none; }", true},
		"under another component":      {source, ".toolbar .go { display: none; }", false},
		"direct child of the form":     {source, ".search > .go { display: none; }", false},
		"on small screens":             {source, "@media (max-width: 9em) { .go { display: none; } }", false},
		"shown again in a state":       {source, styles + ".search.open .go { display: flex; }", false},
		"shown as a button":            {source, styles + ".search button { display: inline; }", false},
		"class of another element":     {source, ".search .field { display: none; }", false},
		"class added at run time":      {strings.Replace(source, `className="go"`, "className={`go ${state}`}", 1), styles, false},
		"props from outside":           {strings.Replace(source, `className="go"`, `className="go" {...rest}`, 1), styles, false},
		"shown by a script":            {source + "document.querySelector('.go').style.display = 'block';\n", styles, false},
		"another stylesheet not read":  {"import 'kit/base.css';\n" + source, styles, false},
		"second import on the line":    {strings.Replace(source, "scss';", "scss'; import 'kit/base.css';", 1), styles, false},
		"menu button of small screens": {strings.Replace(source, `type="submit"`, `type="button"`, 1), styles, false},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{page: example.source, "/app/src/SearchBar.scss": example.styles}
			if name == "props from outside" {
				if found := projectFindings(files, page, rule); len(found) > 0 && found[0].String("contextualReason") != "" {
					t.Error("a spread can bring another class")
				}
				return
			}
			expectContext(t, files, page, rule, example.contextual)
		})
	}
}

func TestElementHiddenByAStyleConstant(t *testing.T) {
	const page = "/app/src/Upload.tsx"
	const source = "const HIDDEN = { display: 'none' };\nexport const Upload = ({ pick }) => <input type=\"file\" style={HIDDEN} onChange={pick} />;\n"
	change := func(old, replacement string) string { return strings.Replace(source, old, replacement, 1) }
	checkEvidence(t, "a11y-missing-form-label", []evidenceExample{
		{"constant", page, source, true},
		{"typed constant", page, change("HIDDEN =", "HIDDEN: React.CSSProperties ="), true},
		{"also chosen elsewhere", page, source + "const rowStyle = done ? HIDDEN : shown;\n", true},
		{"other style", page, change("display: 'none'", "opacity: 0"), false},
		{"variable", page, change("const HIDDEN", "let HIDDEN"), false},
		{"changed later", page, source + "HIDDEN.display = 'block';\n", false},
		{"handed on", page, source + "restyle(HIDDEN);\n", false},
		{"name taken by a prop", page, change("{ pick }", "{ pick, HIDDEN }"), false},
		{"condition", page, change("style={HIDDEN}", "style={open ? {} : HIDDEN}"), false},
	})
}

func TestChoiceInsideAHiddenGroup(t *testing.T) {
	const page = "/app/src/settings.html"
	const choice = `<div role="radio"><label>Fade</label></div></div>`
	checkEvidence(t, "a11y-aria-role-missing-checked", []evidenceExample{
		{"hidden group", page, `<div style="display:none; width:100%" role="radiogroup">` + choice, true},
		{"beside a placeholder named style", page, `<h2 title="{{labels.style}}">Style</h2><div style="display:none" role="radiogroup">` + choice, true},
		{"group a script can find", page, `<div id="fades" style="display:none" role="radiogroup">` + choice, false},
		{"shown group", page, `<div style="width:100%" role="radiogroup">` + choice, false},
		{"dialog that a library opens", page, `<div class="modal fade" style="display:none" role="radiogroup">` + choice, false},
		{"shown by a script", page, `<div style="display:none" role="radiogroup">` + choice + `<script>groups[0].style.display = 'block'</script>`, false},
	})
}
