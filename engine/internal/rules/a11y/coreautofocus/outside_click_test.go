package coreautofocus_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestOutsideClickNeedsAKeyboardDismissal(t *testing.T) {
	const dismiss = "this.visible.next(false);"
	const click = "onClickOutside()"
	for _, test := range []struct {
		name, handler, action, sibling string
		contextual                     bool
	}{
		{"documentation link", click, dismiss, `<a href="/help"><button>Help</button></a>`, false},
		{"unrelated action", click, dismiss, `<button (click)="openHelp()">Help</button>`, false},
		{"disabled", click, dismiss, `<button disabled (click)="onClickOutside()">Close</button>`, false},
		{"hidden", click, dismiss, `<div hidden><button (click)="onClickOutside()">Close</button></div>`, false},
		{"same action", click, dismiss, `<button (click)="onClickOutside()">Close</button>`, true},
		{"escape", click, dismiss, `<section (document:keydown.escape)="onClickOutside()"></section>`, true},
		{"other escape", click, dismiss, `<section (document:keydown.escape)="hideTooltip()"></section>`, false},
		{"not invoked", "onClickOutside", dismiss, "", true},
		{"event only", "onClickOutside($event)", "event?.stopPropagation();", "", true},
		{"telemetry", click, "this.metrics.record('dismiss-attempt');", "", true},
		{"state", click, "this.open = false;", "", false},
		{"emitter", click, "this.openChange.emit(false);", "", false},
		{"same state", click, "this.open = false;", `<button (click)="open = false">Dismiss</button>`, true},
		{"same stream", click, dismiss, `<button (click)="visible.next(false)">Dismiss</button>`, true},
		{"other state", click, "this.open = false;", `<button (click)="other = false">Dismiss</button>`, false},
		{"other close", click, dismiss, `<button (click)="closeHelp()">Help</button>`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			panel := `<div id="panel-background" (click)="` + test.handler + `"></div>`
			script := "export class Panel {\n    onClickOutside(event?: MouseEvent) {\n        " + test.action + "\n    }\n}"
			files := vfstest.FromMap(map[string]string{"/app/panel.ts": script}, true)
			document := template.TemplateDocument("/app/panel.html", "<div>"+panel+test.sibling+"</div>", template.DialectAngular, nil)
			for _, finding := range corerules.CheckMarkupInFileSystem(files, document) {
				if finding.RuleID() == "a11y-clickable-non-interactive" {
					if reason := finding.String("contextualReason"); (reason != "") != test.contextual {
						t.Errorf("got contextual reason %q, want contextual=%t", reason, test.contextual)
					}
					return
				}
			}
			t.Fatal("missing expanded finding")
		})
	}
}
