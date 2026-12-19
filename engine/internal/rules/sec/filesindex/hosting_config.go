// Port of lib/security/files/hosting-config.ts.
package filesindex

import (
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// IsHostingConfigFile is isHostingConfigFile of hosting-config.ts.
func IsHostingConfigFile(file string) bool {
	panic(rule.NotPorted("R-sec-files-index", "IsHostingConfigFile"))
}

// CheckHostingConfig is checkHostingConfig of hosting-config.ts.
func CheckHostingConfig(file string, text string) []model.FileFinding {
	panic(rule.NotPorted("R-sec-files-index", "CheckHostingConfig"))
}
