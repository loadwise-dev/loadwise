//go:build !lwonly || lwonly_O_sec_exposure

package registry

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposureunit"
)

// The security analyzer's per-file context (createAnalyzer's `context`: fileContext, libraryCall, the observed taint
// and the project models of `security.models`) lives in O-sec-exposure, which imports the rule units; the analyzer
// cannot import it.
func init() {
	sec.LinkSecurityContext(secexposureunit.SecurityContextOf, secexposureunit.DeclaredProtectionReasonOf)
	sec.LinkModelUsage(secexposureunit.TakeModelUsageJSON)
}
