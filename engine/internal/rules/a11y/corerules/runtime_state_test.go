package corerules

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestDrawerHiddenByItsStylesheet(t *testing.T) {
	const drawer = `<body><div id="side" class="drawer" aria-hidden="true"><div><button class="close">x</button></div></div></body>`
	for name, sample := range map[string]struct {
		styles     string
		contextual bool
	}{
		"invisible until a class is added": {`.drawer { display: flex; visibility: hidden; } .drawer.active { visibility: visible; }`, true},
		"only moved aside":                 {`.drawer { display: flex; transform: translateX(100%); }`, false},
		"shown again by a plain rule":      {`.drawer { display: flex; visibility: hidden; } div.drawer { visibility: visible; }`, false},
		"hidden only at some widths":       {`.drawer { display: flex; } @media (max-width: 9px) { .drawer { visibility: hidden; } }`, false},
		"hidden only with a second class":  {`.drawer { display: flex; } .drawer.shut { visibility: hidden; }`, false},
	} {
		expectOneReason(t, name, "a.html", "<style>"+sample.styles+"</style>"+drawer, template.DialectHTML, "a11y-aria-hidden-focus", sample.contextual)
	}
}

func TestHeadingBehindAClosedDialog(t *testing.T) {
	const page = `<style>.modal { display: none; } .card { display: none; }</style>`
	for name, sample := range map[string]struct {
		source     string
		contextual bool
	}{
		"compared with a dialog heading": {`<div class="modal"><h2>a</h2></div><h4>b</h4>`, true},
		"both inside the dialog":         {`<div class="modal"><h2>a</h2><h4>b</h4></div>`, false},
		"a hidden card is no dialog":     {`<div class="card"><h2>a</h2></div><h4>b</h4>`, false},
		"the gap stays without it":       {`<h2>z</h2><div class="modal"><h2>a</h2></div><h4>b</h4>`, false},
		"a dialog that is shown":         {`<div class="dialog"><h2>a</h2></div><h4>b</h4>`, false},
	} {
		expectOneReason(t, name, "a.html", page+"<body>"+sample.source+"</body>", template.DialectHTML, "a11y-heading-level-skipped", sample.contextual)
	}
}

func TestStylesheetRulesThatProveNoDialogClosed(t *testing.T) {
	const dialog = `<div class="modal"><h2>a</h2></div><h4>b</h4></body>`
	for name, source := range map[string]string{
		"a print sheet":                `<style media="print">.modal { display: none; }</style><body>`,
		"a style block in a comment":   `<!-- <style>.modal { display: none; }</style> --><body>`,
		"nested under an outer class":  `<style>.kiosk { .modal { display: none; } }</style><body>`,
		"a brace in a string":          `<style>@media print { a::after { content: "}" } .modal { display: none; } }</style><body>`,
		"shown with another display":   `<style>.modal { display: none; } div.modal { display: flow-root; }</style><body>`,
		"a class that displays it too": `<style>.box { display: none; }</style><body><div class="box modal d-flex"><h2>a</h2></div>`,
	} {
		expectOneReason(t, name, "a.html", source+dialog, template.DialectHTML, "a11y-heading-level-skipped", false)
	}
}
