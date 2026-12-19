// Port of lib/security/files/kubernetes.ts.
package filesindex

import (
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// KubernetesRule is kubernetesRule of kubernetes.ts.
const KubernetesRule = "kubernetes-privileged-container"

// KubernetesResult is the `{ findings, coverageNote? }` result of checkKubernetes.
type KubernetesResult struct {
	Findings []model.FileFinding
	// CoverageNote is "" when undefined.
	CoverageNote string
}

// IsKubernetesCandidate is isKubernetesCandidate of kubernetes.ts.
func IsKubernetesCandidate(text string) bool {
	panic(rule.NotPorted("R-sec-files-index", "IsKubernetesCandidate"))
}

// CheckKubernetes is checkKubernetes of kubernetes.ts.
func CheckKubernetes(text string) KubernetesResult {
	panic(rule.NotPorted("R-sec-files-index", "CheckKubernetes"))
}
