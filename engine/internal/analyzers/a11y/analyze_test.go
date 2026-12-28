package a11y

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestRelatedLocationsClonesDocumentReferences(t *testing.T) {
	location := rule.NewObject().Set("file", "inline.tsx").Set("line", 7)
	finding := rule.NewFinding("inline.tsx", 1, 2, "reference", "message")
	finding.Set("related", []*rule.Object{location})
	relatedLocations(finding, "component.tsx")
	value, _ := finding.Get("related")
	mapped := value.([]*rule.Object)[0]
	file, _ := mapped.Get("file")
	line, _ := mapped.Get("line")
	original, _ := location.Get("file")
	if file != "component.tsx" || line != 7 || original != "inline.tsx" {
		t.Fatalf("mapped file = %v, line = %v, original = %v", file, line, original)
	}
}
