package reportcontext

import (
	"testing"
)

func TestTestPathKind(t *testing.T) {
	cases := []struct {
		file string
		want string
	}{
		{"src/app/page.ts", ""},
		{"src/app/page.spec.ts", "test-file"},
		{"src/app/page.int-spec.tsx", "test-file"},
		{"src/app/page-test.mjs", "test-file"},
		{"src/__tests__/page.ts", "test-directory"},
		{"packages/web/tests/helpers.ts", "test-directory"},
		{"src/fixtures/user.ts", "fixture"},
		{"src/__mocks__/db.ts", "fixture"},
		{"src/e2e/login.ts", "e2e"},
		{"src/login.e2e-spec.ts", "e2e"},
		{"src/test-utils/render.ts", "helper"},
		{"src/jest.setup.ts", "helper"},
		{"src/test-helpers.ts", "helper"},
		{"src/contest.ts", ""},
		{"src/auth/token.servertest.ts", "test-file"},
		{"src/table.clienttest.tsx", "test-file"},
		{"src/__e2e__/utils/auth.ts", "e2e"},
		{"src/mcp.gatewaye2e.ts", "e2e"},
		{"src/routes/deployments.latest.ts", ""},
		{"src/openapi.apispec.ts", ""},
		{"e2e_tests/setup/a.ts", "e2e"},
		{"scripts/test-project/a.ts", "test-directory"},
		{"scripts/hosting-tests/a.ts", "test-directory"},
		{"types/tests.ts", "test-file"},
		{"src/features/lab-tests/a.ts", ""},
		{`src\__tests__\page.ts`, "test-directory"},
	}
	for _, testCase := range cases {
		if got := testPathKind(testCase.file); got != testCase.want {
			t.Errorf("testPathKind(%q) = %q, want %q", testCase.file, got, testCase.want)
		}
	}
}

func TestIsVendoredMinified(t *testing.T) {
	cases := map[string]bool{
		"src/vendor/lib.js":   true,
		"vendor/lib.js":       true,
		"src/lib.min.js":      true,
		"web/main.dart.js":    true,
		"src/dart.js":         false,
		"src/lib-min.mjs":     true,
		"src/vendors/lib.js":  false,
		"src/lib.minify.js":   false,
		`src\vendor\lib.js`:   true,
		"src/app/service.tsx": false,
	}
	for file, want := range cases {
		if got := IsVendoredMinified(file); got != want {
			t.Errorf("IsVendoredMinified(%q) = %v, want %v", file, got, want)
		}
	}
}

func TestHasReviewMarkers(t *testing.T) {
	if !HasReviewMarkers("x\n// loadwise-reviewed a -- b\n") {
		t.Error("marker not found")
	}
	if HasReviewMarkers("// loadwise reviewed") {
		t.Error("marker found in text without it")
	}
}

func TestIsLoopRule(t *testing.T) {
	cases := map[string]bool{
		"prisma-query-in-loop":    true,
		"orm-query-in-loop":       true,
		"service-query-in-loop":   false,
		"sequential-http-in-loop": false,
		"array-repeated-find":     false,
		"query-in-loop":           false,
	}
	for ruleID, want := range cases {
		if got := IsLoopRule(ruleID); got != want {
			t.Errorf("IsLoopRule(%q) = %v, want %v", ruleID, got, want)
		}
	}
}
