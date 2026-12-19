// Port of lib/security/files/terraform.ts.
package filesinjection

import (
	"strings"

	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// CheckTerraform is checkTerraform of terraform.ts. Found by a Node-side scanner (outside program jobs).
func CheckTerraform(text string) []model.FileFinding {
	panic(rule.NotPorted("R-sec-files-injection", "CheckTerraform"))
}

// IsTerraformFile is isTerraformFile of terraform.ts.
func IsTerraformFile(file string) bool {
	baseName := file[strings.LastIndexAny(file, `/\`)+1:]
	// terraformName is /\.tf$/i: only the ASCII letters t and f have case variants here.
	return len(baseName) >= 3 && strings.EqualFold(baseName[len(baseName)-3:], ".tf")
}
