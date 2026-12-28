package corerules

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestPolymerAttributeBinding(t *testing.T) {
	for source, wanted := range map[string]int{
		`<div aria-label$="[[title]]" role="main"></div>`:   0,
		`<div aria-lable$="[[title]]"></div>`:               1,
		`<div aria-label$="title"></div>`:                   1,
		`<img src="a.png" alt$="{{name}}">`:                 0,
		`<div hidden$="[[off]]"><img src="a.png"></div>`:    1,
		`<img src="a.png" role$="[[kind]]">`:                1,
		`<input type$="[[kind]]">`:                          1,
		`<video src="a" muted$="[[off]]" autoplay></video>`: 1,
	} {
		document := template.TemplateDocument("yp-view.html", source, template.DialectHTML, nil)
		findings := CheckMarkupInFileSystem(nil, document)
		if len(findings) != wanted {
			t.Errorf("%s: %d findings, want %d", source, len(findings), wanted)
		}
	}
}
