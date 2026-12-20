package text

import (
	"slices"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// tables is the "text" section of the finisher data (scripts/go-engine/finish-data/text.mjs).
type tables struct {
	ReviewDirective struct {
		ProtectedRules []string `json:"protectedRules"`
		Extensions     []string `json:"extensions"`
	} `json:"reviewDirective"`
}

var loadTables = sync.OnceValue(func() *tables {
	loaded := &tables{}
	if !data.Section("text", loaded) {
		panic("finish/text: finish-data.json has no text section; run scripts/go-engine/finish-data.mjs")
	}
	return loaded
})

// supportsReviewDirective is supportsReviewDirective: a `// loadwise-reviewed` comment can dismiss the finding, which
// excludes declared contracts and files that are not JavaScript or TypeScript.
func supportsReviewDirective(finding *jsv.Object, windows bool) bool {
	directive := loadTables().ReviewDirective
	if slices.Contains(directive.ProtectedRules, jsString(finding.Get("ruleId"))) {
		return false
	}
	file, ok := finding.Get("file").(string)
	if !ok {
		return false
	}
	return slices.Contains(directive.Extensions, jskit.ToLowerCase(pathFlavor{windows: windows}.extname(file)))
}
