package coreresource

import (
	"testing"

	"github.com/microsoft/typescript-go/internal/ast"
)

func TestVendoredFolder(test *testing.T) {
	cases := map[string]bool{
		"src/vendor/a.js":     true,
		"Vendors/a.js":        true,
		"a/third-party/x.ts":  true,
		"third_party/x.ts":    true,
		"public/ASSETS/x.js":  true,
		"compiled/x.js":       true,
		"src/revendor/a.js":   false,
		"src/vendorish/a.js":  false,
		"src/compiled-a/x.js": false,
		"assets.ts":           false,
	}
	for path, expected := range cases {
		if VendoredFolder.Test(path) != expected {
			test.Errorf("VendoredFolder.Test(%q) != %v", path, expected)
		}
	}
}

func TestOperatorKinds(test *testing.T) {
	if !IsAssignmentOperator(ast.KindEqualsToken) || !IsAssignmentOperator(ast.KindCaretEqualsToken) {
		test.Error("assignment range must include = and ^=")
	}
	if IsAssignmentOperator(ast.KindEqualsEqualsToken) || IsAssignmentOperator(ast.KindPlusToken) {
		test.Error("== and + are not assignments")
	}
	if !IsEqualityOperator(ast.KindExclamationEqualsToken) || IsEqualityOperator(ast.KindLessThanToken) {
		test.Error("equality operators")
	}
	if !IsNegatedEquality(ast.KindExclamationEqualsEqualsToken) || IsNegatedEquality(ast.KindEqualsEqualsToken) {
		test.Error("negated equality")
	}
}
