package analysis

import (
	"slices"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const bundlerConfigCopyReason = "Vite writes this timestamped copy of its configuration while loading it; review the configuration it was made from."

var (
	// Vite writes `<config>.timestamp-<time>[-<hash>].mjs`, electron-vite `electron.vite.config.<time>.mjs`.
	bundlerConfigCopy = regexp.MustCompile(`\.config\.[cm]?[jt]s\.timestamp-\d{10,}(?:-[0-9a-f]+)?\.mjs$|(?:^|[/.])vite\.config\.\d{13}\.mjs$`)
	// The rules whose findings in such a copy have nothing to edit.
	bundlerConfigCopyRules = []string{"arguments-object", "deprecated-node-api", "unsafe-wide-type", "var-declaration"}
)

func contextualizeBundlerConfigCopy(file string, findings []*rule.Finding) {
	if len(findings) == 0 || !bundlerConfigCopy.MatchString(system.NormalizeSlashes(file)) {
		return
	}
	for index, finding := range findings {
		if finding.String("contextualReason") == "" && slices.Contains(bundlerConfigCopyRules, finding.RuleID()) {
			findings[index] = withModuleReason(finding, bundlerConfigCopyReason)
		}
	}
}
