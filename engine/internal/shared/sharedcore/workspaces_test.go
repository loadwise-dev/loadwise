package sharedcore

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/diagnostics"
)

func TestMissingPackageBase(t *testing.T) {
	for _, testCase := range []struct {
		message   *diagnostics.Message
		base      string
		tolerated bool
	}{
		{diagnostics.File_0_not_found, "@org/tsconfig/base.json", true},
		{diagnostics.File_0_not_found, "./.wxt/tsconfig", true},
		{diagnostics.File_0_not_found, "./base", false},
		{diagnostics.Cannot_read_file_0, "/repo/app/.svelte-kit/tsconfig.json", true},
		{diagnostics.Cannot_read_file_0, "/repo/app/tsconfig.base.json", false},
	} {
		_, tolerated := MissingPackageBase(ast.NewCompilerDiagnostic(testCase.message, testCase.base), "/repo/app")
		if tolerated != testCase.tolerated {
			t.Errorf("MissingPackageBase(%q) = %v", testCase.base, tolerated)
		}
	}
}
