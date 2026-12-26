package servicecallsservice

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

// Expected values come from semver 7.8.6: validRange(version), subset(range, "2.x") and intersects(range, "2.x").
func TestSemverRangeFunctionsMatchNodeSemver(t *testing.T) {
	cases := []struct {
		version        string
		valid          bool
		formatted      string
		subsetOfTwoX   bool
		intersectsTwoX bool
	}{
		{"2.2.36", true, "2.2.36", true, true},
		{"^2.2.36", true, ">=2.2.36 <3.0.0-0", true, true},
		{"~2.1.0", true, ">=2.1.0 <2.2.0-0", true, true},
		{"2.x", true, ">=2.0.0 <3.0.0-0", true, true},
		{"2", true, ">=2.0.0 <3.0.0-0", true, true},
		{"2.0", true, ">=2.0.0 <2.1.0-0", true, true},
		{"2.*", true, ">=2.0.0 <3.0.0-0", true, true},
		{"^2", true, ">=2.0.0 <3.0.0-0", true, true},
		{">=2.0.0 <3.0.0", true, ">=2.0.0 <3.0.0", false, true},
		{">=2.0.0", true, ">=2.0.0", false, true},
		{">=2", true, ">=2.0.0", false, true},
		{">2.1", true, ">=2.2.0", false, true},
		{"<3", true, "<3.0.0-0", false, true},
		{"<=2.9", true, "<2.10.0-0", false, true},
		{"<2.5.1", true, "<2.5.1", false, true},
		{"3.0.0", true, "3.0.0", false, false},
		{"^3.0.0", true, ">=3.0.0 <4.0.0-0", false, false},
		{"*", true, "*", false, true},
		{"", true, "*", false, true},
		{"x", true, "*", false, true},
		{"latest", false, "", false, false},
		{"git+https://github.com/x/y.git", false, "", false, false},
		{"file:../x", false, "", false, false},
		{"1.2.3 - 2.4.5", true, ">=1.2.3 <=2.4.5", false, true},
		{"1 - 2", true, ">=1.0.0 <3.0.0-0", false, true},
		{"^2.0.0 || ^3.0.0", true, ">=2.0.0 <3.0.0-0||>=3.0.0 <4.0.0-0", false, true},
		{"^1.0.0 || 2.x", true, ">=1.0.0 <2.0.0-0||>=2.0.0 <3.0.0-0", false, true},
		{"2.2.0-beta.1", true, "2.2.0-beta.1", false, false},
		{"^2.2.0-beta.1", true, ">=2.2.0-beta.1 <3.0.0-0", false, true},
		{">=2.2.0-rc.1 <3.0.0", true, ">=2.2.0-rc.1 <3.0.0", false, true},
		{"~2.2.x", true, ">=2.2.0 <2.3.0-0", true, true},
		{"^0.2.0", true, ">=0.2.0 <0.3.0-0", false, false},
		{"^0.0.3", true, ">=0.0.3 <0.0.4-0", false, false},
		{"<2.0.0-0", true, "<2.0.0-0", false, false},
		{">2.0.0 <1.0.0", true, ">2.0.0 <1.0.0", true, false},
		{"= 2.3.4", true, "2.3.4", true, true},
		{"v2.3.4", true, "2.3.4", true, true},
		{">= 2.1.0 < 2.9.0", true, ">=2.1.0 <2.9.0", true, true},
		{"2.x || 3.x", true, ">=2.0.0 <3.0.0-0||>=3.0.0 <4.0.0-0", false, true},
		{"^2.1.0 ^2.2.0", true, ">=2.1.0 <3.0.0-0 >=2.2.0", true, true},
		{">2.3.4 <2.3.5", true, ">2.3.4 <2.3.5", true, true},
		{"^2.0.0-0", true, ">=2.0.0-0 <3.0.0-0", false, true},
		{">=2.0.0-0 <3.0.0-0", true, ">=2.0.0-0 <3.0.0-0", false, true},
		{"~> 2.1", true, ">=2.1.0 <2.2.0-0", true, true},
		{"2.3.4+build.5", true, "2.3.4", true, true},
		{">1.x", true, ">=2.0.0", false, true},
		{"<=2.x", true, "<3.0.0-0", false, true},
		{">=3 <2", true, ">=3.0.0 <2.0.0-0", true, false},
		{"1.x || >=3", true, ">=1.0.0 <2.0.0-0||>=3.0.0", false, false},
		{"^2.1 || ^3.1", true, ">=2.1.0 <3.0.0-0||>=3.1.0 <4.0.0-0", false, true},
		{"  ^2.5.0  ", true, ">=2.5.0 <3.0.0-0", true, true},
		{"2.0.0 - 2.9.9", true, ">=2.0.0 <=2.9.9", true, true},
		{"^2.0.0 <2.5.0", true, ">=2.0.0 <3.0.0-0 <2.5.0", true, true},
		{">=2.5.0 <=2.5.0", true, ">=2.5.0 <=2.5.0", true, true},
		{"2.5.0 || >=3.0.0", true, "2.5.0||>=3.0.0", false, true},
		{"~2", true, ">=2.0.0 <3.0.0-0", true, true},
		{"~2.0", true, ">=2.0.0 <2.1.0-0", true, true},
		{"^2.x", true, ">=2.0.0 <3.0.0-0", true, true},
		{">=2.x <3", true, ">=2.0.0 <3.0.0-0", true, true},
		{"4294967296.0.0", true, "4294967296.0.0", false, false},
		{"^9007199254740993.0.0", false, "", false, false},
		{"2.99999999999999999999.0", false, "", false, false},
		{"1.2.3.4", false, "", false, false},
		{"a || b", false, "", false, false},
		{"^2.0.0 || bad", false, "", false, false},
		{"||", true, "*", false, true},
		{"2.0.0 ||", true, "*", false, true},
	}
	for _, testCase := range cases {
		formatted, valid := semverValidRange(testCase.version)
		if valid != testCase.valid || formatted != testCase.formatted {
			t.Errorf("validRange(%q) = %q, %v; want %q, %v", testCase.version, formatted, valid, testCase.formatted, testCase.valid)
			continue
		}
		if !valid {
			continue
		}
		if got := semverSubset(formatted, "2.x"); got != testCase.subsetOfTwoX {
			t.Errorf("subset(%q, 2.x) = %v; want %v", formatted, got, testCase.subsetOfTwoX)
		}
		if got := semverIntersects(formatted, "2.x"); got != testCase.intersectsTwoX {
			t.Errorf("intersects(%q, 2.x) = %v; want %v", formatted, got, testCase.intersectsTwoX)
		}
	}
}

func TestHasLegacyMongoDriver(t *testing.T) {
	for version, want := range map[string]bool{"^2.2.36": true, "~2.1.0": true, "2.x": true, "^3.0.0": false, "latest": false, ">=2.0.0": false, "*": false} {
		if got := hasLegacyMongoDriver(version, true); got != want {
			t.Errorf("hasLegacyMongoDriver(%q) = %v; want %v", version, got, want)
		}
	}
	if hasLegacyMongoDriver("", false) {
		t.Error("a missing version is not a legacy driver")
	}
}

func TestDocumentedModelTag(t *testing.T) {
	for line, want := range map[string]string{
		" * @param {object} deps.Model - Bookshelf model": "deps.Model",
		"\t* @param {object} deps.user bookshelf model\r": "deps.user",
	} {
		match := documentedModelTag.Exec(strings.TrimSuffix(line, "\r"))
		if match == nil {
			t.Errorf("%q should be a documented model", line)
			continue
		}
		if field, _ := match.Group(1); field != want {
			t.Errorf("%q documents %q; want %q", line, field, want)
		}
	}
	for _, line := range []string{" * @param {object} deps - bookshelf model", " * @param {string} deps.user bookshelf model", " * @param {object} deps.user bookshelf models"} {
		if documentedModelTag.Test(line) {
			t.Errorf("%q should not be a documented model", line)
		}
	}
}

func TestOverlongSemverRangeIsInvalid(t *testing.T) {
	jsretest.FinishesSoon(t, func() {
		if _, ok := newSemverRange(jsretest.Hostile("v")); ok {
			t.Error("accepted")
		}
	})
}
