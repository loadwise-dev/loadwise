package corerules_test

import (
	"strings"
	"testing"
)

func TestTypelessButtonOfAStepWithoutFields(t *testing.T) {
	const page = "/app/src/wizard.component.html"
	const source = `<form name="wizard" novalidate>
  @if (step === 1) { <p>{{ 'Welcome' | translate }}</p><button (click)="step = 2">Next</button> }
  @if (step === 2) { <input name="title" aria-label="Title" [(ngModel)]="title"> }
</form>`
	for name, example := range map[string]struct {
		source, imports string
		contextual      bool
	}{
		"fields in another step":     {source, "FormsModule", true},
		"no fields at all":           {strings.Replace(source, "<input", "<span", 1), "FormsModule", false},
		"field in the same step":     {strings.Replace(source, "<p>", `<input name="first" aria-label="First"><p>`, 1), "FormsModule", false},
		"field in every step":        {strings.Replace(source, "novalidate>", `novalidate><input name="first" aria-label="First">`, 1), "FormsModule", false},
		"steps shown together":       {strings.Replace(source, "step === 2", "other === 2", 1), "FormsModule", false},
		"component that holds one":   {strings.Replace(source, "<p>", `<app-profile></app-profile><p>`, 1), "FormsModule", false},
		"template from elsewhere":    {strings.Replace(source, "<p>", `<div [ngTemplateOutlet]="fields"></div><p>`, 1), "FormsModule", false},
		"native form":                {source, "RouterModule", false},
		"form with a submit handler": {strings.Replace(source, "novalidate", `(ngSubmit)="finish()"`, 1), "FormsModule", false},
	} {
		t.Run(name, func(t *testing.T) {
			expectContext(t, map[string]string{
				page:                           example.source,
				"/app/src/wizard.component.ts": "import { FormsModule } from '@angular/forms';\n@Component({ templateUrl: './wizard.component.html', imports: [" + example.imports + "] })\nexport class WizardComponent { step = 1; }\n",
				"/app/package.json":            `{"name":"app","dependencies":{"@angular/forms":"^19.0.0"}}`,
			}, page, "a11y-button-missing-type", example.contextual)
		})
	}
}
