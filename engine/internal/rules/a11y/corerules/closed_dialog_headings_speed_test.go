package corerules

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

// A generated documentation page holds thousands of elements and brings a stylesheet of thousands of rules.
func TestManyElementsBesideManyStyleRulesStayFast(t *testing.T) {
	var page strings.Builder
	page.WriteString("<html lang=\"en\"><head><style>")
	for index := range 4000 {
		fmt.Fprintf(&page, ".rule-%d .part { color: red; margin: %dpx; padding: 1px 2px 3px 4px; background: transparent }\n", index, index)
	}
	page.WriteString("</style></head><body><h1>Title</h1><h3>Skipped</h3>")
	for index := range 10000 {
		fmt.Fprintf(&page, "<p class=\"line row-%d\">text</p>", index)
	}
	page.WriteString("</body></html>")
	document := template.TemplateDocument("api.html", page.String(), template.DialectHTML, nil)
	start := time.Now()
	CheckMarkupInFileSystem(nil, document)
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("10000 elements beside 4000 rules took %s", elapsed)
	}
}
