package corerules_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestMatMenuButtonOwnership(t *testing.T) {
	const menu = `<form id="compose">
		<button type="button" [matMenuTriggerFor]="commands">Commands</button>
		<mat-menu #commands="matMenu">
			<button mat-menu-item (click)="clear()">Clear</button>
		</mat-menu>
	</form>`
	for _, sample := range []struct {
		name, before, after string
		report              bool
	}{
		{"overlay", "", "", false},
		{"export after class", `#commands="matMenu"`, `class="actions" #commands='matMenu'`, false},
		{"own form", "mat-menu-item", `mat-menu-item form="compose"`, true},
		{"nested form", `<button mat-menu-item (click)="clear()">Clear</button>`, `<form><button mat-menu-item (click)="save()">Save</button></form>`, true},
		{"literal attributes", `(click)`, `onclick`, true},
		{"quoted example", `#commands="matMenu"`, `title='open #commands="matMenu"'`, true},
		{"ordinary menu", `#commands="matMenu"`, `id="matMenu"`, true},
		{"other export", `#commands="matMenu"`, `#commands="popup"`, true},
		{"ordinary button", "mat-menu-item", "mat-button", true},
		{"trigger", `type="button"`, `(click)="openMenu()"`, true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			view := strings.Replace(menu, sample.before, sample.after, 1)
			document := template.TemplateDocument("compose.component.html", view, template.DialectAngular, nil)
			reports := 0
			for _, finding := range corerules.CheckMarkupInFileSystem(nil, document) {
				if finding.RuleID() == "a11y-button-missing-type" {
					reports++
				}
			}
			if reports > 1 || (reports == 1) != sample.report {
				t.Errorf("got %d button findings, want report %t", reports, sample.report)
			}
		})
	}
}
