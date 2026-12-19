// Port of lib/security/files/secrets.ts.
package filesindex

import (
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// TokenSearchPattern is tokenSearchPattern of secrets.ts: the shared provider formats as ERE for `git grep`. It is
// computed from the provider credential formats at module load in TS. Skeleton: empty until the bodies land.
var TokenSearchPattern string

// CheckSecrets is checkSecrets of secrets.ts. samplePath is nil when undefined, which defaults to `file`.
func CheckSecrets(file string, text string, samplePath *string) []model.FileFinding {
	panic(rule.NotPorted("R-sec-files-index", "CheckSecrets"))
}
