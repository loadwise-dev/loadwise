package securitybindingsexpress

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
)

func TestIsPublicRoute(t *testing.T) {
	cases := map[string]bool{
		"app/routes/webhooks.stripe.ts":         true,
		"app/routes/webhook.ts":                 true,
		"app/routes/unsubscribe.tsx":            true,
		"app/routes/_index.tsx":                 false,
		"app/routes/dashboard._index.tsx":       false,
		"app/routes/login._index.tsx":           true,
		"app/routes/sign-in.tsx":                true,
		"app/routes/sign_up.tsx":                true,
		"app/routes/sign.tsx":                   false,
		"app/routes/forgot-password.tsx":        true,
		"app/routes/reset.password.tsx":         false,
		"app/routes/auth/route.ts":              true,
		"app/routes/webhooks/route.ts":          true,
		"app/routes/settings/route.tsx":         false,
		"src/routes/login/+page.server.ts":      true,
		"src/routes/admin/+page.server.ts":      false,
		"src\\routes\\invite\\+page.server.mjs": true,
		"app\\routes\\Callback.tsx":             true,
		"app/routes/webhooks.stripe.events.ts":  false,
		"app/routes/account.tsx":                false,
		"":                                      false,
	}
	for fileName, expected := range cases {
		if actual := IsPublicRoute(fileName); actual != expected {
			t.Errorf("IsPublicRoute(%q) = %v, want %v", fileName, actual, expected)
		}
	}
}

func TestPosixBasenameWithoutExtension(t *testing.T) {
	cases := map[string]string{
		"a.ts":       "a",
		"a.b.ts":     "a.b",
		".bashrc":    ".bashrc",
		"a.":         "a",
		"route":      "route",
		"..":         "..",
		"dir/a.test": "a",
	}
	for input, expected := range cases {
		if actual := posixBasenameWithoutExtension(nodepath.Posix.Basename(input)); actual != expected {
			t.Errorf("basename(%q, extname) = %q, want %q", input, actual, expected)
		}
	}
}

func TestPosixDirname(t *testing.T) {
	cases := map[string]string{
		"a/b/c.ts": "a/b",
		"c.ts":     ".",
		"/c.ts":    "/",
		"a/b/":     "a",
		"":         ".",
	}
	for input, expected := range cases {
		if actual := nodepath.Posix.Dirname(input); actual != expected {
			t.Errorf("nodepath.Posix.Dirname(%q) = %q, want %q", input, actual, expected)
		}
	}
}

func TestSveltekitPageServer(t *testing.T) {
	for input, expected := range map[string]bool{
		"+page.server.ts":  true,
		"+page.server.mjs": true,
		"+page.server.tsx": false,
		"+page.ts":         false,
		"x+page.server.ts": false,
	} {
		if actual := SVELTEKIT_PAGE_SERVER.Test(input); actual != expected {
			t.Errorf("SVELTEKIT_PAGE_SERVER.Test(%q) = %v, want %v", input, actual, expected)
		}
	}
}

func TestAuthNamePatterns(t *testing.T) {
	if !authName.Test("requireUser") || !authName.Test("Session") || authName.Test("fetchData") {
		t.Error("authName case-insensitive matching differs from the TypeScript regex")
	}
	if !localAuthGuard.Test("requireUserId") || !localAuthGuard.Test("AUTHENTICATE") || localAuthGuard.Test("requireAdmin") {
		t.Error("localAuthGuard differs from the TypeScript regex")
	}
	if !booleanAuthName.Test("isAdmin") || !booleanAuthName.Test("has_role") || booleanAuthName.Test("issue") || booleanAuthName.Test("canon") {
		t.Error("booleanAuthName lookahead differs from the TypeScript regex")
	}
}
