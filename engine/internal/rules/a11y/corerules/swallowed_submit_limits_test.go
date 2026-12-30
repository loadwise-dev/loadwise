package corerules_test

import (
	"maps"
	"strings"
	"testing"
)

// The second button of every form is a side action behind an earlier submit button.
func TestCancelledSubmitThatStillDoesSomething(t *testing.T) {
	const folder = "/app/src/app/"
	const page, class = folder + "device.component.html", folder + "device.component.ts"
	const markup = `<form><input name="title"><button (click)="stepBack()">Previous</button><button (click)="discardAll()">Discard</button></form>`
	const component = `import {FormsModule} from "@angular/forms";
@Component({imports: [FormsModule], templateUrl: "./device.component.html"})
export class DeviceComponent {}`
	const material = `{"dependencies": {"@angular/material": "17"}}`
	form := func(tag string) string { return strings.Replace(markup, "<form>", tag, 1) }
	first := func(tag string) string { return strings.Replace(markup, "<button", tag, 1) }
	body := func(text string) string { return strings.Replace(component, "{}", "{"+text+"}", 1) }
	for name, example := range map[string]struct {
		files    map[string]string
		reported bool
	}{
		"nothing listens":               {nil, false},
		"known form attributes":         {map[string]string{page: form(`<form #draft="ngForm" class="wide" [class.busy]="busy" (keydown.enter)="stay()" novalidate>`)}, false},
		"browser shows its messages":    {map[string]string{page: form(`<form ngNativeValidate>`)}, true},
		"directive that hears submit":   {map[string]string{page: form(`<form clrForm>`)}, true},
		"handler around the form":       {map[string]string{page: `<div (submit)="save()">` + markup + `</div>`}, true},
		"host listener":                 {map[string]string{class: body(`@HostListener('submit') save() {}`)}, true},
		"observable of the event":       {map[string]string{class: body(`start() { fromEvent(this.form, 'submit').subscribe() }`)}, true},
		"values committed on submit":    {map[string]string{class: body(`form = new FormGroup({}, {updateOn: 'submit'})`)}, true},
		"form event stream":             {map[string]string{class: body(`isSent = (event) => event instanceof FormSubmittedEvent`)}, true},
		"first may be a plain button":   {map[string]string{page: first(`<button [type]="kind"`)}, true},
		"first is of another form":      {map[string]string{page: first(`<button form="search"`)}, true},
		"first is in a tab":             {map[string]string{page: strings.Replace(strings.Replace(markup, "<button", "<mat-tab><button", 1), "</button>", "</button></mat-tab>", 1)}, true},
		"both in a tab":                 {map[string]string{page: strings.Replace(strings.Replace(markup, "<button", "<mat-tab><button", 1), "</form>", "</mat-tab></form>", 1)}, false},
		"nested conditional branch":     {map[string]string{page: `<form><input><mat-tab><div *ngIf="open"><button (click)="stepBack()">Previous</button></div><button (click)="discardAll()">Discard</button></mat-tab></form>`}, true},
		"earlier sibling after branch":  {map[string]string{page: `<form><input><mat-tab><ng-template><button type="submit">Other</button></ng-template><button type="submit">Save</button><button (click)="discardAll()">Discard</button></mat-tab></form>`}, false},
		"global error style":            {map[string]string{"/app/src/styles.scss": `form.ng-submitted .ng-invalid { border-color: red; }`}, true},
		"own error style":               {map[string]string{folder + "device.component.css": `.ng-submitted .ng-invalid { color: red; }`}, true},
		"child fields with Material":    {map[string]string{page: strings.Replace(markup, "<input", "<app-address></app-address><input", 1), "/app/package.json": material}, true},
		"Material without child fields": {map[string]string{"/app/package.json": material}, false},
		"another component's template":  {map[string]string{class: strings.Replace(component, "device.component.html", "other.component.html", 1)}, true},
		"two components in one file":    {map[string]string{class: component + "\n@Component({template: ''}) export class Row {}"}, true},
		"another library's module":      {map[string]string{class: strings.Replace(component, "@angular/forms", "@vendor/forms", 1)}, true},
	} {
		t.Run(name, func(t *testing.T) {
			files := map[string]string{page: markup, class: component, "/app/package.json": `{}`}
			maps.Copy(files, example.files)
			findings := projectFindings(files, page, "a11y-button-missing-type")
			if len(findings) == 0 {
				t.Fatal("lost the finding")
			}
			if got := findings[len(findings)-1].String("contextualReason") == ""; got != example.reported {
				t.Errorf("reported = %v, want %v", got, example.reported)
			}
		})
	}
}

func TestTemplateNamedWithoutComponentSuffix(t *testing.T) {
	const page = "/app/src/mail.page.html"
	const markup = `<form [formGroup]="form"><button (click)="testMail()">Test</button><button (click)="discardAll()">Discard</button></form>`
	for class, reported := range map[string]int{
		`@Component({templateUrl: './mail.page.html'}) export class MailPage {}`:                                     1,
		`@Component({templateUrl: 'mail.page.html'}) export class MailPage {}`:                                       1,
		`@Component({templateUrl: './mail.page.html'}) export class MailPage { failed = () => this.ref.submitted; }`: 2,
	} {
		count := 0
		for _, finding := range projectFindings(map[string]string{page: markup, "/app/src/mail.page.ts": class}, page, "a11y-button-missing-type") {
			if finding.String("contextualReason") == "" {
				count++
			}
		}
		if count != reported {
			t.Errorf("%s: %d reported, want %d", class, count, reported)
		}
	}
}
