package literalawaits

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestInProcessModules(t *testing.T) {
	cases := map[string]bool{
		"@peculiar/x509": true, "@peculiar/asn1-schema": true, "pkijs": true, "asn1js": true,
		"@peculiar/webcrypto": false, "pkijs/extra": false, "": false, "xasn1js": false,
	}
	for module, want := range cases {
		if got := inProcessModules.MatchString(module); got != want {
			t.Errorf("inProcessModules(%q) = %v; want %v", module, got, want)
		}
	}
}

func TestIsWriteOperator(t *testing.T) {
	cases := map[ast.Kind]bool{
		ast.KindPlusPlusToken: true, ast.KindMinusMinusToken: true, ast.KindPlusToken: false, ast.KindExclamationToken: false,
	}
	for operator, want := range cases {
		if got := isWriteOperator(operator); got != want {
			t.Errorf("isWriteOperator(%v) = %v; want %v", operator, got, want)
		}
	}
}
