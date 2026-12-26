package corerules

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestClickThatRunsTheSubmitHandlerToo(t *testing.T) {
	for source, twice := range map[string]bool{
		`<form (ngSubmit)="save()"><button (click)="save()">Save</button></form>`:                   true,
		`<form (ngSubmit)="save('all')"><button (click)="save('all')">Save</button></form>`:         true,
		`<form (ngSubmit)="save('all')"><button (click)="save('draft')">Save draft</button></form>`: false,
		`<form (ngSubmit)="save()"><button (click)="close()">Close</button></form>`:                 false,
		`<form><button (click)="save()">Save</button></form>`:                                       false,
	} {
		document := template.TemplateDocument("/app/src/edit.component.html", source, template.DialectAngular, nil)
		form := document.Roots[0]
		click := template.AttributeNamed(form.Children[0], "onclick")
		if got := runsTwice(form, click, document); got != twice {
			t.Errorf("runsTwice = %v, want %v for %s", got, twice, source)
		}
	}
}

func TestOnlyCall(t *testing.T) {
	for handler, call := range map[string]string{
		"handleSave":      "handleSave()",
		"this.handleSave": "this.handleSave()",
		"() => save()":    "save()",
		"(event) => { event.preventDefault(); save(); }": "save()",
		"() => setStep(step - 1)":                        "setStep(step - 1)",
		"() => save":                                     "",
		"() => { save(); close(); }":                     "",
	} {
		if got := onlyCall(handler); got != call {
			t.Errorf("onlyCall(%q) = %q, want %q", handler, got, call)
		}
	}
}
