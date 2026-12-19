package secexposure

import (
	"slices"
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
)

// Expected values come from running the TypeScript functions in Node.
func TestNameWords(test *testing.T) {
	cases := map[string][]string{
		"userPassword":  {"user", "password"},
		"JWT_SECRET":    {"jwt", "secret"},
		"OTPCode":       {"otp", "code"},
		"":              {},
		"__a--b":        {"a", "b"},
		"apiKey2Value":  {"api", "key2", "value"},
		"HTMLParser":    {"html", "parser"},
		"a":             {"a"},
		"ABC":           {"abc"},
		"aB":            {"a", "b"},
		"_x_":           {"x"},
		"user.password": {"user", "password"},
		"passwordHash1": {"password", "hash1"},
	}
	for name, want := range cases {
		if got := NameWords(name); !slices.Equal(got, want) {
			test.Errorf("NameWords(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestDigestName(test *testing.T) {
	cases := map[string]string{"SHA-256": "sha256", "sha-1": "sha1", "sha-": "sha-", "sha-1x": "sha-1x", "SHA256": "sha256", "md5": "md5"}
	for algorithm, want := range cases {
		if got := DigestName(algorithm); got != want {
			test.Errorf("DigestName(%q) = %q, want %q", algorithm, got, want)
		}
	}
}

func TestMountPaths(test *testing.T) {
	if got := JoinedPath("/api/", "/users"); got != "/api/users" {
		test.Errorf("JoinedPath = %q", got)
	}
	if got := JoinedPath("", "/users"); got != "/users" {
		test.Errorf("JoinedPath empty mount = %q", got)
	}
	if got := JoinedPath("/api", ""); got != "/api" {
		test.Errorf("JoinedPath empty path = %q", got)
	}
	if !PrefixLimited("/api/auth", "/api/auth/login") || !PrefixLimited("/api/auth/", "/api/auth") {
		test.Error("a prefix covers its own path and the paths below it")
	}
	if PrefixLimited("/api/auth", "/api/authors") {
		test.Error("a prefix must not cover a longer sibling")
	}
	if PrefixLimited("/api", DynamicPath+"/x") {
		test.Error("a dynamic path is never covered")
	}
}

func TestMatchesPrefix(test *testing.T) {
	cases := []struct {
		name   string
		prefix any
		want   PrefixMatch
	}{
		{"NG_APP_X", "NG_APP_", PrefixMatchMatches},
		{"NG_APP_X", "^NG_APP_", PrefixMatchMatches},
		{"NG_APP_X", "(NG_APP_|PUBLIC_)", PrefixMatchMatches},
		{"PUBLIC_X", "(?:NG_APP_|PUBLIC_)", PrefixMatchMatches},
		{"OTHER", "(?:NG_APP_|PUBLIC_)", PrefixMatchExcludes},
		{"NG_APP_X", "NG_(APP|WEB)_", PrefixMatchMatches},
		{"NG_WEB_X", "NG_(?:APP|WEB)_", PrefixMatchMatches},
		{"NG_WEB_X", "NG_(APP|WEB)", PrefixMatchMatches},
		{"A", "(a", PrefixMatchUnknown},
		{"A", ".*", PrefixMatchUnknown},
		{"A", "", PrefixMatchMatches},
		{"A", "(?:", PrefixMatchUnknown},
		{"x", ")(", PrefixMatchUnknown},
		{"NG_APP_X", "NG_(APP)_X", PrefixMatchMatches},
		{"NG_APP_X", 5, PrefixMatchUnknown},
	}
	for _, testCase := range cases {
		if got := matchesPrefix(testCase.name, testCase.prefix); got != testCase.want {
			test.Errorf("matchesPrefix(%q, %v) = %q, want %q", testCase.name, testCase.prefix, got, testCase.want)
		}
	}
}

func TestDeclaredRange(test *testing.T) {
	manifest := Manifest{
		"dependencies":    map[string]any{"react": "^18.0.0", "weird": 3.0},
		"devDependencies": map[string]any{"weird": "1.0.0"},
	}
	if got, ok := DeclaredRange(manifest, "react"); !ok || got != "^18.0.0" {
		test.Errorf("react = %q, %v", got, ok)
	}
	// A non-string range in the first field falls through to the next field.
	if got, ok := DeclaredRange(manifest, "weird"); !ok || got != "1.0.0" {
		test.Errorf("weird = %q, %v", got, ok)
	}
	if _, ok := DeclaredRange(manifest, "vue"); ok {
		test.Error("vue is not declared")
	}
}

// An equal-length root keeps the first project of angular.json, as Object.values does; a deeper root wins.
func TestOwningProjectKeepsFileOrder(test *testing.T) {
	config, err := jskit.JSONParse(`{"projects":{"web":{"root":"apps/a"},"api":{"root":"apps/b"},"deep":{"root":"apps/a/b"},"b2":{"root":"apps/a"}}}`)
	if err != nil {
		test.Fatal(err)
	}
	workspace := angularWorkspace{config: config, directory: "/ws"}
	owner, ok := owningProject(workspace, "/ws/apps/a/x.ts")
	record, isRecord := recordOf(owner)
	if !ok || !isRecord || member(record, "root") != "apps/a" {
		test.Fatalf("owner = %v", owner)
	}
	if projects, _ := workspaceProjects(workspace); projects.Keys()[0] != "web" {
		test.Fatal("project keys lost their order")
	}
	deepOwner, _ := owningProject(workspace, "/ws/apps/a/b/x.ts")
	deepRecord, _ := recordOf(deepOwner)
	if member(deepRecord, "root") != "apps/a/b" {
		test.Errorf("deeper root must win, got %v", deepOwner)
	}
}

// Expected values come from ts.getLeadingCommentRanges(text, 0) with the TypeScript regex in Node.
func TestJSXImportSourcePragma(test *testing.T) {
	cases := []struct {
		text string
		want string
	}{
		{"/** @jsxImportSource solid-js */\nconst a=1", "solid-js"},
		{"// @jsxImportSource react\nx", "react"},
		{"#!/usr/bin/env node\n/* @jsxImportSource foo */\nx", "foo"},
		{"import x from 'y'\n/* @jsxImportSource foo */", ""},
		{"\n\n/* @jsxImportSource a */ // @jsxImportSource b\nx", "a"},
		{"/* nothing */\n/* @jsxImportSource second */\nx", "second"},
		{"\uFEFF/* @jsxImportSource bom */\nx", "bom"},
		{"/* a */ x /* @jsxImportSource late */", ""},
		{"// c1\n\n// @jsxImportSource gap\nx", "gap"},
		{"/*\n * @jsxImportSource multi\n */\n", "multi"},
		{"", ""},
	}
	for _, testCase := range cases {
		got, _ := jsxImportSourcePragma(testCase.text)
		if got != testCase.want {
			test.Errorf("jsxImportSourcePragma(%q) = %q, want %q", testCase.text, got, testCase.want)
		}
	}
}
