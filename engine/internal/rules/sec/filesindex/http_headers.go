// Port of lib/security/files/http-headers.ts.
package filesindex

import (
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// ConfiguredHeader is a response header a file explicitly sets.
type ConfiguredHeader struct {
	Name  string
	Value string
	Line  int
	// Column is nil when undefined.
	Column *int
}

// CheckConfiguredHeaders is checkConfiguredHeaders of http-headers.ts. isReflectedOrigin is nil when undefined.
func CheckConfiguredHeaders(headers []ConfiguredHeader, isReflectedOrigin func(value string) bool) []model.FileFinding {
	panic(rule.NotPorted("R-sec-files-index", "CheckConfiguredHeaders"))
}
