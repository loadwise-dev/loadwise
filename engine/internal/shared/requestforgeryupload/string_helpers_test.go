package requestforgeryupload

import "testing"

func TestReplaceDynamicSegments(test *testing.T) {
	// Expected values come from running the TypeScript function in Node.
	cases := map[string]string{
		"api/[token]/login": "api/-/login",
		"a[b":               "a[b",
		"[a][b]c":           "--c",
		"x[[y]]z":           "x-]z",
		"[":                 "[",
		"a]b[c":             "a]b[c",
		"x/[id]/2fa":        "x/-/2fa",
	}
	for input, expected := range cases {
		if actual := replaceDynamicSegments(input); actual != expected {
			test.Errorf("replaceDynamicSegments(%q) = %q, want %q", input, actual, expected)
		}
	}
}

func TestEndsWithDynamicBeforeTwoFactor(test *testing.T) {
	cases := map[string]bool{
		"a/[id]/2fa":      true,
		"[id]/2fa":        true,
		"x/]/otp/":        false,
		"a/[b]/c/[d]/mfa": true,
		"[a]/2fa/":        true,
		"plain/2fa":       false,
		"]/2fa":           false,
	}
	for input, expected := range cases {
		if actual := endsWithDynamicBeforeTwoFactor(input); actual != expected {
			test.Errorf("endsWithDynamicBeforeTwoFactor(%q) = %v, want %v", input, actual, expected)
		}
	}
}

func TestIsCredentialAction(test *testing.T) {
	cases := map[string]bool{
		"login":               true,
		"signIn":              true,
		"handleSignUp":        true,
		"resetPasswordAction": true,
		"loginWithPassword":   true,
		"logout":              false,
		"submitRegisterForm":  true,
		"verifyOTP":           true,
		"loginWith":           false,
	}
	for input, expected := range cases {
		if actual := isCredentialAction(input); actual != expected {
			test.Errorf("isCredentialAction(%q) = %v, want %v", input, actual, expected)
		}
	}
}

func TestPathContextReason(test *testing.T) {
	if reason := pathContextReason("login"); reason != "" {
		test.Errorf("a plain credential path has no reason, got %q", reason)
	}
	if reason := pathContextReason("[token]/verify"); reason != bearerTokenReason {
		test.Errorf("a dynamic segment only: got %q", reason)
	}
	if reason := pathContextReason("2fa/setup"); reason != twoFactorManagementReason {
		test.Errorf("two-factor setup: got %q", reason)
	}
}

func TestRoutePatterns(test *testing.T) {
	next := NextRoute.Exec("src/app/api/login/route.ts")
	if next == nil {
		test.Fatal("NextRoute must match")
	}
	if group, _ := next.Group(1); group != "api/login/" {
		test.Fatalf("NextRoute group 1 = %q", group)
	}
	root := NextRoute.Exec("app/route.js")
	if root == nil {
		test.Fatal("NextRoute must match a root route")
	}
	if group, matched := root.Group(1); !matched || group != "" {
		test.Fatalf("a root route matches with an empty group, got %q %v", group, matched)
	}
	nuxt := NuxtRoute.Exec("server/api/auth/login.post.ts")
	if nuxt == nil {
		test.Fatal("NuxtRoute must match")
	}
	if first, _ := nuxt.Group(1); first != "auth/login" {
		test.Fatalf("NuxtRoute group 1 = %q", first)
	}
	if method, _ := nuxt.Group(2); method != "post" {
		test.Fatalf("NuxtRoute group 2 = %q", method)
	}
	if NextPagesApi.Exec("pages/index.ts") != nil {
		test.Fatal("NextPagesApi must not match a page")
	}
}

func TestIsSchemePrefix(test *testing.T) {
	cases := map[string]bool{
		"https://":   true,
		"HTTP://":    true,
		"http://":    true,
		"https://\n": false,
		"ftp://":     false,
		"https:/":    false,
		"":           false,
	}
	for input, expected := range cases {
		if actual := isSchemePrefix(input); actual != expected {
			test.Errorf("isSchemePrefix(%q) = %v, want %v", input, actual, expected)
		}
	}
}

func TestSeparatorHelpers(test *testing.T) {
	if !endsInSeparator("dir/") || !endsInSeparator(`dir\`) || endsInSeparator("dir") || endsInSeparator("dir/\n") {
		test.Error("endsInSeparator")
	}
	if !hasAnySeparator("a/b") || !hasAnySeparator(`a\b`) || hasAnySeparator(".txt") {
		test.Error("hasAnySeparator")
	}
}

func TestFixedHostAlternation(test *testing.T) {
	for _, source := range []string{`^api\.example\.com$`, `^(api\.example\.com|cdn\.example\.com)$`, `^(?:a|b-c)$`} {
		if !fixedHostAlternation.Test(source) {
			test.Errorf("%q should be a fixed host alternation", source)
		}
	}
	for _, source := range []string{`api\.example\.com`, `^.*\.example\.com$`, `^(a|b.c)$`} {
		if fixedHostAlternation.Test(source) {
			test.Errorf("%q should not be a fixed host alternation", source)
		}
	}
}
