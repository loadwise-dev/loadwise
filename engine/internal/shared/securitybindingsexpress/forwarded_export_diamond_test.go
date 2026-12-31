package securitybindingsexpress

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

// Barrels that all re-export each other's next level reach every file through exponentially many paths.
func TestForwardedExportThroughADiamondOfBarrels(t *testing.T) {
	const levels, width = 14, 3
	files := map[string]string{"route.ts": "export * from './l1f0';\nexport * from './l1f1';\n"}
	for level := 1; level < levels; level++ {
		var barrel strings.Builder
		for next := range width {
			fmt.Fprintf(&barrel, "export * from './l%df%d';\n", level+1, next)
		}
		for index := range width {
			files[fmt.Sprintf("l%df%d.ts", level, index)] = barrel.String()
		}
	}
	for index := range width {
		files[fmt.Sprintf("l%df%d.ts", levels, index)] = "export const other = 1;\n"
	}
	files[fmt.Sprintf("l%df0.ts", levels)] = "export const action = 1;\n"
	project := testprogram.New(t, files)
	route := project.File(t, "route.ts")
	jsretest.FinishesSoon(t, func() {
		if forwarded := ForwardedExport(route, "action", project.Checker, nil, nil); forwarded == nil || forwarded.Value.Text() != "action" {
			t.Errorf("ForwardedExport(action) = %+v", forwarded)
		}
		if forwarded := ForwardedExport(route, "absent", project.Checker, nil, nil); forwarded != nil {
			t.Errorf("ForwardedExport(absent) = %+v, want nil", forwarded)
		}
	})
}
