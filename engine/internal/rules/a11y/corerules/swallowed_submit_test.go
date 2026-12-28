package corerules_test

import (
	"strings"
	"testing"
)

func TestSubmitThatAngularSwallows(t *testing.T) {
	const page, class = "/app/src/device.component.html", "/app/src/device.component.ts"
	const markup = `<form><input name="title"><button (click)="stepBack()">Previous</button><button (click)="proceedStep()">Go on</button></form>`
	const standalone = `import {FormsModule} from "@angular/forms";
@Component({standalone: true, imports: [FormsModule], templateUrl: "./device.component.html"})
export class DeviceComponent {}`
	const declared = `@Component({templateUrl: "./device.component.html"}) export class DeviceComponent {}`
	const module = `import {FormsModule} from "@angular/forms";
@NgModule({imports: [CommonModule, FormsModule], declarations: [DeviceComponent]}) export class DeviceModule {}`
	// The finding checked is the second button's; the first stays reported as the one Enter clicks.
	for name, example := range map[string]struct {
		markup, class, module string
		reported              int
	}{
		"standalone component":   {markup, standalone, "", 1},
		"declaring module":       {markup, declared, module, 1},
		"exported directive":     {strings.Replace(markup, "<form>", `<form #draft="ngForm">`, 1), declared, "", 1},
		"module without forms":   {markup, declared, strings.Replace(module, "CommonModule, FormsModule", "CommonModule", 1), 2},
		"module of another":      {markup, declared, strings.Replace(module, "[DeviceComponent]", "[OtherComponent]", 1), 2},
		"nothing imports forms":  {markup, declared, "", 2},
		"submit handler":         {strings.Replace(markup, "<form>", `<form (ngSubmit)="save()">`, 1), standalone, "", 2},
		"native form":            {strings.Replace(markup, "<form>", `<form ngNoForm>`, 1), standalone, "", 2},
		"action":                 {strings.Replace(markup, "<form>", `<form action="/save">`, 1), standalone, "", 2},
		"dialog form":            {strings.Replace(markup, "<form>", `<form method="dialog">`, 1), standalone, "", 2},
		"errors after a submit":  {strings.Replace(markup, "<input", `<span *ngIf="draft.submitted">!</span><input`, 1), standalone, "", 2},
		"earlier one on its own": {strings.Replace(markup, "<button", "<button *ngIf=\"ready\"", 1), standalone, "", 2},
		"earlier one repeated":   {strings.Replace(markup, "<button", "<button *ngFor=\"let step of steps\"", 1), standalone, "", 2},
		"earlier block closed": {`<form><input name="title">@if (step === 1) {<button (click)="stepBack()">Previous</button>}
@if (step === 2) {<button (click)="proceedStep()">Go on</button>}</form>`, standalone, "", 2},
		"same block": {`<form><input name="title">@if (step === 2) {<button (click)="stepBack()">Previous</button>
<button (click)="proceedStep()">{{ label }}</button>}</form>`, standalone, "", 1},
	} {
		files := map[string]string{page: example.markup, class: example.class}
		if example.module != "" {
			files["/app/src/device.module.ts"] = example.module
		}
		reported := 0
		for _, finding := range projectFindings(files, page, "a11y-button-missing-type") {
			if finding.String("contextualReason") == "" {
				reported++
			}
		}
		if reported != example.reported {
			t.Errorf("%s: %d reported, want %d", name, reported, example.reported)
		}
	}
}
