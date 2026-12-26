package coreautofocus

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestHeadingInsidePresentationalRoleIsNotInOutline(t *testing.T) {
	for body, want := range map[string]int{
		`<h1>a</h1><button><h3>b</h3></button>`:               0,
		`<h1>a</h1><button><h2>b</h2></button><h3>c</h3>`:     0,
		`<h1>a</h1><div role="tab"><h3>b</h3></div>`:          0,
		`<h1>a</h1><div role="region"><h3>b</h3></div>`:       1,
		`<h1>a</h1><button role="region"><h3>b</h3></button>`: 1,
		`<h1>a</h1><summary><h3>b</h3></summary>`:             1,
	} {
		document := template.TemplateDocument("/work/page.html", "<html><body>"+body+"</body></html>", template.DialectHTML, nil)
		got := 0
		for _, root := range document.Roots {
			got += len(SkippedHeadingFindings(document, root))
		}
		if got != want {
			t.Errorf("%s: got %d findings, want %d", body, got, want)
		}
	}
}
