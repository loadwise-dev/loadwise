package authcryptoplaintext

import (
	"slices"
	"strings"
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

func TestMinimumMajor(test *testing.T) {
	cases := []struct {
		rangeText string
		major     float64
		ok        bool
	}{
		{"^18.2.0", 18, true},
		{"~18", 18, true},
		{">=18", 18, true},
		{">=18 >=19", 19, true},
		{">18.1", 18, true},
		{"<19", 0, true},
		{"18.x", 18, true},
		{"=18.3.1", 18, true},
		{">= 18", 18, true},
		{"18 - 19", 18, true},
		{"^17 || ^18", 17, true},
		{"^19 || ^18.2", 18, true},
		{"*", 0, false},
		{"latest", 0, false},
		{"workspace:*", 0, false},
		{"", 0, false},
		{"^18 || latest", 0, false},
		{"19.0.0-rc.1", 19, true},
	}
	for _, current := range cases {
		major, ok := minimumMajor(current.rangeText)
		if ok != current.ok || (ok && major != current.major) {
			test.Errorf("minimumMajor(%q) = %v, %v; want %v, %v", current.rangeText, major, ok, current.major, current.ok)
		}
	}
}

func TestSemverMajor(test *testing.T) {
	cases := []struct {
		version string
		major   int
		ok      bool
	}{
		{"4.1.0", 4, true},
		{"v3.14.1", 3, true},
		{" 4.0.0 ", 4, true},
		{"4.0.0-beta.1+build.5", 4, true},
		{"4.0", 0, false},
		{"04.0.0", 0, false},
		{"latest", 0, false},
		{"", 0, false},
		{"9007199254740992.0.0", 0, false},
	}
	for _, current := range cases {
		major, ok := semverMajor(current.version)
		if ok != current.ok || (ok && major != current.major) {
			test.Errorf("semverMajor(%q) = %v, %v; want %v, %v", current.version, major, ok, current.major, current.ok)
		}
	}
}

func TestClassifyName(test *testing.T) {
	cases := map[string]nameClass{
		"":                nameClassNone,
		"resetToken":      nameClassSecret,
		"API_KEY_secret":  nameClassSecret,
		"apiKey":          nameClassSecret,
		"sessionId":       nameClassSecret,
		"userPin":         nameClassSecret,
		"mapping":         nameClassNone,
		"retryToken":      nameClassNone,
		"jitter":          nameClassNone,
		"userId":          nameClassIdentifier,
		"id":              nameClassIdentifier,
		"asalt":           nameClassNone,
		"user_salt":       nameClassSecret,
		"OTPCode":         nameClassSecret,
		"requestID":       nameClassNone,
		"correlationId":   nameClassIdentifier,
		"somethingPlain":  nameClassNone,
		"verificationUrl": nameClassSecret,
	}
	for name, want := range cases {
		if got := classifyName(name); got != want {
			test.Errorf("classifyName(%q) = %q; want %q", name, got, want)
		}
	}
}

func TestModelKeyAndHashedName(test *testing.T) {
	for name, want := range map[string]string{"UserEntity": "user", "UserSchema": "user", "UserMODEL": "user", "Account": "account", "ModelThing": "modelthing"} {
		if got := modelKey(name); got != want {
			test.Errorf("modelKey(%q) = %q; want %q", name, got, want)
		}
	}
	for name, want := range map[string]bool{"passwordHash": true, "hashedPassword": true, "password_digest": true, "password": false, "bcryptedValue": false, "encryptedPassword": true, "": false} {
		if got := isHashedName(name); got != want {
			test.Errorf("isHashedName(%q) = %v; want %v", name, got, want)
		}
	}
	for name, want := range map[string]bool{"password": true, "Password": true, "USER_PASSWORD": true, "passwordConfirm": false, "": false} {
		if got := isPasswordKey(name); got != want {
			test.Errorf("isPasswordKey(%q) = %v; want %v", name, got, want)
		}
	}
}

func TestHashFunctionAndPaths(test *testing.T) {
	for name, want := range map[string]bool{"hash": true, "hashSync": true, "hashPassword": true, "HASH": true, "scrypt": true, "scryptSync": true, "pbkdf2Sync": true, "hashAll": false, "": false} {
		if got := hashFunction.Test(name); got != want {
			test.Errorf("hashFunction.Test(%q) = %v; want %v", name, got, want)
		}
	}
	for path, want := range map[string]bool{"/login": true, "/api/queue-token": true, "/sign-in": true, "/signing": false, "/auth/token": true, "/loginx": false, "/forgot-password": true} {
		if got := credentialPath.Test(path); got != want {
			test.Errorf("credentialPath.Test(%q) = %v; want %v", path, got, want)
		}
	}
	for path, want := range map[string]bool{"/token": true, "/queue-token": false, "/auth/token": true} {
		if got := StandaloneTokenPath.Test(path); got != want {
			test.Errorf("StandaloneTokenPath.Test(%q) = %v; want %v", path, got, want)
		}
	}
	for file, want := range map[string]bool{"a/b.test.ts": true, "a/__tests__/b.ts": true, "a/b.spec.mjs": true, "a/b.ts": false, "src/__tests__": false} {
		if got := registeredTestSource.Test(file); got != want {
			test.Errorf("registeredTestSource.Test(%q) = %v; want %v", file, got, want)
		}
	}
	for file, want := range map[string]bool{".gitlab-ci.yml": true, "ci/app.gitlab-ci.yaml": true, "a\\.gitlab-ci.yml": true, "gitlab-ci.yml": false} {
		if got := IsGitlabCiFile(file); got != want {
			test.Errorf("IsGitlabCiFile(%q) = %v; want %v", file, got, want)
		}
	}
}

func object(pairs ...any) *rule.Object {
	result := rule.NewObject()
	for index := 0; index < len(pairs); index += 2 {
		result.Set(pairs[index].(string), pairs[index+1])
	}
	return result
}

func TestValidateSecurityModels(test *testing.T) {
	valid := object(
		"sanitizers", []any{object("module", "./lib/clean", "export", "clean", "kinds", []any{"sql", "html"})},
		"validators", []any{object("module", "validator", "export", "isEmail", "kinds", []any{"sql"}, "argument", float64(0), "safeWhen", "returns")},
		"rateLimiters", []any{object("module", "@scope/limit", "export", "default")},
	)
	var problems []string
	ValidateSecurityModels(valid, &problems)
	if len(problems) != 0 {
		test.Fatalf("valid models reported %v", problems)
	}

	invalid := object(
		"sanitizers", []any{
			object("module", "../escape", "export", "1bad", "kinds", []any{"sql", "sql", "nope", float64(3)}, "extra", true),
			"not an object",
			object("module", "./a", "export", "a", "kinds", []any{}),
		},
		"validators", []any{
			object("module", "/abs", "export", "x", "kinds", []any{"sql"}, "argument", float64(-1), "safeWhen", "maybe", "method", "bad name"),
			object("module", "ok", "export", "x", "kinds", []any{"sql"}),
			object("module", "ok", "export", "x", "kinds", []any{"sql"}),
		},
		"authChecks", "nope",
		"unknownGroup", []any{},
	)
	problems = nil
	ValidateSecurityModels(invalid, &problems)
	joined := strings.Join(problems, "\n")
	for _, want := range []string{
		`unknown key "extra" in security.models.sanitizers[0]. Allowed keys: module, export, method, kinds.`,
		`security.models.sanitizers[0].module "../escape" must be a module specifier as imports write it, or a path inside the project starting with "./".`,
		`security.models.sanitizers[0].export must be an exported name, or "default".`,
		`security.models.sanitizers[0].kinds has unknown sink kind "nope"; use sql, nosql, ldap, shell, executable, secret-comparison, code, regex, regex-subject, url, redirect, path, xpath, archive-path, html, header, proto-key, mass-assignment, template, trust-boundary.`,
		`security.models.sanitizers[0].kinds has unknown sink kind 3; use sql,`,
		`security.models.sanitizers[0].kinds lists a sink kind twice.`,
		`security.models.sanitizers[1] must be an object with module, export, method, kinds.`,
		`security.models.sanitizers[2].kinds must be a non-empty array of sink kinds: sql, nosql,`,
		`security.models.validators[0].module "/abs" must be a module specifier as imports write it, or a path inside the project starting with "./".`,
		`security.models.validators[0].method must be a method name.`,
		`security.models.validators[0].argument must be a zero-based argument index.`,
		`security.models.validators[0].safeWhen must be true, false or "returns".`,
		`security.models.validators[2] is a duplicate declaration.`,
		`security.models.authChecks must be an array.`,
		`unknown key "unknownGroup" in security.models. Allowed keys: sanitizers, validators, rateLimiters, csrfProtections, authChecks.`,
	} {
		if !strings.Contains(joined, want) {
			test.Errorf("missing problem %q in:\n%s", want, joined)
		}
	}
	if slices.Contains(problems, "security.models.validators[1] is a duplicate declaration.") {
		test.Errorf("the first declaration must not be a duplicate")
	}

	problems = nil
	ValidateSecurityModels([]any{}, &problems)
	if !slices.Equal(problems, []string{"security.models must be an object."}) {
		test.Errorf("array models reported %v", problems)
	}
}

func TestProjectPathAndKinds(test *testing.T) {
	if !IsProjectPath("./a") || IsProjectPath("a") || IsProjectPath("../a") {
		test.Errorf("IsProjectPath is startsWith('./')")
	}
	if kinds := ModelSinkKinds(); len(kinds) != 20 || kinds[0] != "sql" || kinds[19] != "trust-boundary" {
		test.Errorf("ModelSinkKinds = %v", kinds)
	}
}
