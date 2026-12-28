package depsexposure

import (
	"slices"
	"testing"
)

func TestIsSecretEnvName(test *testing.T) {
	for name, want := range map[string]bool{
		"STRIPE_SECRET_KEY":          true,
		"SECRET":                     true,
		"DB_PASSWORD":                true,
		"DISABLE_PASSWORD_LOGIN":     false,
		"SERVICE_ROLE_KEY":           true,
		"SUPABASE_ANON_KEY":          false,
		"STRIPE_PUBLISHABLE_KEY":     false,
		"MYSECRET":                   false,
		"X_DATABASE_URL":             true,
		"NEXT_PUBLIC_API_URL":        false,
		"GOOGLE_SERVICE_ACCOUNT_KEY": true,
	} {
		if got := IsSecretEnvName(name); got != want {
			test.Errorf("IsSecretEnvName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestExposedPrefix(test *testing.T) {
	prefix, ok := exposedPrefix("NEXT_PUBLIC_STRIPE_SECRET_KEY", allPublicPrefixes)
	if !ok || prefix != "NEXT_PUBLIC_" {
		test.Errorf("got %q %v", prefix, ok)
	}
	if _, ok := exposedPrefix("NEXT_PUBLIC_ANALYTICS_ID", allPublicPrefixes); ok {
		test.Error("a non-secret name must not be exposed")
	}
	if _, ok := exposedPrefix("PUBLIC_SECRET", []string{"VITE_"}); ok {
		test.Error("a name without the prefix must not match")
	}
}

func TestEnvStyleName(test *testing.T) {
	for key, want := range map[string]string{
		"stripeSecretKey":   "STRIPE_SECRET_KEY",
		"stripe-secret-key": "STRIPE_SECRET_KEY",
		"clientIDSecret":    "CLIENT_ID_SECRET",
		"apiKey2Secret":     "API_KEY2_SECRET",
		"a.b.password":      "A_B_PASSWORD",
		"PASSWORD":          "PASSWORD",
	} {
		if got := envStyleName(key); got != want {
			test.Errorf("envStyleName(%q) = %q, want %q", key, got, want)
		}
	}
}

func TestIsPublicRuntimeKey(test *testing.T) {
	for _, entry := range []struct {
		keys []string
		want bool
	}{
		{[]string{"runtimeConfig", "public", "apiSecret"}, true},
		{[]string{"runtimeConfig", "public"}, false},
		{[]string{"runtimeConfig", "private", "apiSecret"}, false},
		{[]string{"$production", "runtimeConfig", "public", "x"}, true},
		{[]string{"$env", "staging", "runtimeConfig", "public", "x"}, true},
		{[]string{"other", "runtimeConfig", "public", "x"}, false},
		{[]string{"app", "public", "x"}, false},
	} {
		if got := isPublicRuntimeKey(entry.keys); got != entry.want {
			test.Errorf("isPublicRuntimeKey(%v) = %v, want %v", entry.keys, got, entry.want)
		}
	}
}

func TestIsSensitiveName(test *testing.T) {
	for name, want := range map[string]bool{
		"sessionId":          true,
		"PHPSESSID":          true,
		"connect.sid":        true,
		"authToken":          true,
		"access_token":       true,
		"residence":          false,
		"accessibility_mode": false,
		"jwt":                true,
		"theme":              false,
		"":                   false,
		"XSRFToken":          true,
	} {
		if got := isSensitiveName(name); got != want {
			test.Errorf("isSensitiveName(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestCurrentParameter(test *testing.T) {
	for prefix, want := range map[string]string{
		`attachment; filename=`:                 ` filename=`,
		`attachment; filename="a;b`:             ` filename="a;b`,
		`attachment; filename="a\"b; name=`:     ` filename="a\"b; name=`,
		`attachment; name="x"; filename*=UTF-8`: ` filename*=UTF-8`,
		`filename=`:                             `filename=`,
		``:                                      ``,
	} {
		if got := currentParameter(prefix); got != want {
			test.Errorf("currentParameter(%q) = %q, want %q", prefix, got, want)
		}
	}
}

func TestJoinList(test *testing.T) {
	for _, entry := range []struct {
		items []string
		want  string
	}{
		{nil, ""},
		{[]string{"a"}, "a"},
		{[]string{"a", "b"}, "a and b"},
		{[]string{"a", "b", "c"}, "a, b and c"},
	} {
		if got := joinList(entry.items); got != entry.want {
			test.Errorf("joinList(%v) = %q, want %q", entry.items, got, entry.want)
		}
	}
}

func TestAssessHeader(test *testing.T) {
	for _, entry := range []struct {
		attributes     string
		scriptReadable bool
		missing        []string
		definite       bool
	}{
		{"", false, []string{"httpOnly", "secure", "sameSite"}, true},
		{"; HttpOnly; Secure; SameSite=Lax", false, []string{}, false},
		{"; httponly", false, []string{"secure", "sameSite"}, false},
		{"", true, []string{"secure", "sameSite"}, false},
		{"; Secure ;", true, []string{"sameSite"}, false},
	} {
		got := assessHeader(entry.attributes, entry.scriptReadable)
		if !slices.Equal(got.missing, entry.missing) || got.definite != entry.definite {
			test.Errorf("assessHeader(%q, %v) = %+v, want %v %v", entry.attributes, entry.scriptReadable, got, entry.missing, entry.definite)
		}
	}
}

func TestClearingAttributePattern(test *testing.T) {
	for attributes, want := range map[string]bool{
		"; Max-Age=0; Path=/":                     true,
		"; max-age = -1":                          true,
		"; Max-Age=3600":                          false,
		"; Expires=Thu, 01 Jan 1970 00:00:00 GMT": true,
		"; expires=thu, 1 jan 1970":               true,
		"; Expires=Fri, 01 Jan 2027":              false,
	} {
		if got := clearingAttributePattern.Test(attributes); got != want {
			test.Errorf("clearingAttributePattern(%q) = %v, want %v", attributes, got, want)
		}
	}
}

func TestFilenameParameterPattern(test *testing.T) {
	match := filenameParameterPattern.Exec("  filename*=\nUTF-8''x")
	if match == nil {
		test.Fatal("the s flag must let the value span a line break")
	}
	if rest, _ := match.Group(1); rest != "\nUTF-8''x" {
		test.Errorf("group 1 = %q", rest)
	}
	if filenameParameterPattern.Exec("name=x") != nil {
		test.Error("only a filename parameter matches")
	}
	for text, want := range map[string]bool{`"abc`: true, `"abc"`: false, `"a\"b`: true, `abc`: false} {
		if got := openQuotePattern.Test(text); got != want {
			test.Errorf("openQuotePattern(%q) = %v, want %v", text, got, want)
		}
	}
}
