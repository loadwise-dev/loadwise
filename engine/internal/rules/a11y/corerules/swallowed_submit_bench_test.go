package corerules_test

import (
	"strings"
	"testing"
)

// Each iteration parses one Angular template and checks its component and declaring module.
func BenchmarkSwallowedSubmitFile(b *testing.B) {
	const page = "/app/src/device.component.html"
	const sections = 12
	const form = `<form>
  <label>Device name<input name="title"></label>
  <button (click)="stepBack()">Previous</button>
  <button (click)="proceedStep()">Go on</button>
</form>
`
	files := map[string]string{
		page:                           strings.Repeat(form, sections),
		"/app/src/device.component.ts": `@Component({templateUrl: "./device.component.html"}) export class DeviceComponent {}`,
		"/app/src/device.module.ts": `import {FormsModule} from "@angular/forms";
@NgModule({imports: [CommonModule, FormsModule], declarations: [DeviceComponent]}) export class DeviceModule {}`,
	}
	b.ReportAllocs()
	for b.Loop() {
		findings := projectFindings(files, page, "a11y-button-missing-type")
		reported := 0
		for _, finding := range findings {
			if finding.String("contextualReason") == "" {
				reported++
			}
		}
		if reported != sections || len(findings)-reported != sections {
			b.Fatalf("got %d reported and %d contextual buttons, want %d each", reported, len(findings)-reported, sections)
		}
	}
}
