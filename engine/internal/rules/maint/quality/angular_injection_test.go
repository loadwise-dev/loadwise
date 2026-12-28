package quality

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestAngularInjectedParameters(t *testing.T) {
	for text, want := range map[string]string{
		"app.controller('Cart', function ($scope, Orders, Stock, Prices, Users, Mail) { $scope.total = 1 })": angularInjectionReason,
		"class Cart { constructor($q, Orders, Stock, Prices, Users, Mail) { this.wait = $q } }":              angularInjectionReason,
		"app.factory('Cart', ['A', 'B', 'C', 'D', 'E', 'F', function (a, b, c, d, e, f) { return a }])":      angularInjectionReason,
		"app.factory('Cart', ['A', 'B', function (a, b, c, d, e, f) { return a }])":                          "",
		"app.factory('Cart', [first, 'B', 'C', 'D', 'E', 'F', function (a, b, c, d, e, f) { return a }])":    "",
		"function addRow($row, name, price, tax, count, note) { return $row }":                               "",
	} {
		findings := CheckSizeLimits(vfstest.FromMap(map[string]any{"/project/package.json": "{}"}, true), parseTypeScript(text, "/project/src/cart.js"), "src/cart.js", nil, nil)
		if len(findings) != 1 || findings[0].RuleID() != "long-parameter-list" || findings[0].String("contextualReason") != want {
			t.Errorf("%s: got %v", text, findings)
		}
	}
}
