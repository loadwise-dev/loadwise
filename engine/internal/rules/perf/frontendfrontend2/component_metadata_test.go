package frontendfrontend2

import "testing"

func TestAngularChangeDetectionMetadata(t *testing.T) {
	const imports = `import { Component, ChangeDetectionStrategy } from "@angular/core";
        const key = "changeDetection";
        const explicit = ChangeDetectionStrategy.OnPush;
        const configured = {changeDetection: explicit};
        const headings = {template: "Heading"};
        declare const property: string;
        declare const settings: object;
    `
	for _, example := range []struct {
		options string
		want    string
	}{
		{`template: "Hello"`, onPushReason},
		{`["template"]: "Hello"`, onPushReason},
		{`template: "Hello", ...{template: "Other"}`, onPushReason},
		{`...headings`, onPushReason},
		{`[property]: "Hello"`, onPushReason},
		{`template: "Hello", [property]: "Other"`, onPushReason},
		{`[property]: explicit`, onPushReason},
		{`...settings`, onPushReason},
		{`...settings, template: "Hello"`, onPushReason},
		{`template: "Hello", ...settings`, onPushReason},
		{`changeDetection: explicit`, noFinding},
		{`["changeDetection"]: explicit`, noFinding},
		{`[key]: explicit`, noFinding},
		{`...{changeDetection: explicit}`, noFinding},
		{`...{[key]: explicit}`, noFinding},
		{`...configured`, noFinding},
		{`changeDetection: explicit, ...settings`, noFinding},
		{`...settings, changeDetection: explicit`, noFinding},
	} {
		source := imports + "@Component({" + example.options + "}) export class Panel {}"
		if got := findingState(t, "panel.component.ts", source, "angular-default-change-detection"); got != example.want {
			t.Errorf("%s: reason = %q, want %q", example.options, got, example.want)
		}
	}
}
