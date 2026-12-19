// Port of lib/security/files/azure-pipelines.ts.
package exposureprototype

import (
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

var azurePipelinesPath = jsre.MustCompile(`(?:^|\/)(?:azure-pipelines\.ya?ml|\.azure-pipelines\/[^/]+\.ya?ml)$`, "i")

// IsAzurePipelinesFile is isAzurePipelinesFile of azure-pipelines.ts. Outside program jobs: Node runs these; declared
// because H-sec-files-ci imports them.
func IsAzurePipelinesFile(file string) bool {
	return azurePipelinesPath.Test(system.NormalizeSlashes(file))
}

// CheckAzurePipelines stays unported: it walks a YAML tree (secmisc.ParseCiDocuments and the other ci-shared helpers,
// which wait for a Go YAML parser behind the secmisc shapes), and Node runs it outside program jobs.
func CheckAzurePipelines(file string, text string) []model.FileFinding {
	panic(rule.NotPorted("R-sec-exposure-prototype", "CheckAzurePipelines"))
}
