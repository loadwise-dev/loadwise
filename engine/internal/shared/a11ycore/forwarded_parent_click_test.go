package a11ycore

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

func TestForwardedActionFollowsCurrentClass(t *testing.T) {
	const source = `class Row {
  open = () => {};
  activate = (e: MouseEvent) => { e.stopPropagation(); this.open(); };
  render() { return <div onClick={this.open}><button type="button" onClick={this.activate}>Open</button></div>; }
}`
	for _, action := range []string{"open", "other"} {
		file := strings.Replace(source, "this.open();", "this."+action+"();", 1)
		document := clickDocument(t, "/repo/row.tsx", file)
		click := template.AttributeNamed(document.Roots[0].Children[0], "onclick")
		if click == nil || click.ForwardsParentClick != (action == "open") {
			t.Fatalf("unexpected click evidence for %s: %+v", action, click)
		}
		encoded, err := json.Marshal(click)
		if err != nil || strings.Contains(string(encoded), "ForwardsParentClick") {
			t.Fatalf("private evidence serialized: %s, %v", encoded, err)
		}
	}
}
