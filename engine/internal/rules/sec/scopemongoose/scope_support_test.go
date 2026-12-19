package scopemongoose

import (
	"encoding/json"
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

func TestCapitalizeFirst(t *testing.T) {
	cases := map[string]string{"invoice": "Invoice", "Invoice": "Invoice", "élan": "Élan", "i": "I"}
	for spelling, want := range cases {
		if got := capitalizeFirst(spelling); got != want {
			t.Errorf("capitalizeFirst(%q) = %q, want %q", spelling, got, want)
		}
	}
}

func TestScalarPathName(t *testing.T) {
	for _, accepted := range []string{"title", "_id", "a1_b2"} {
		if !scalarPathName.MatchString(accepted) {
			t.Errorf("%q should be accepted", accepted)
		}
	}
	// JavaScript's `$` without the m flag does not match before a final newline, and neither does Go's.
	for _, rejected := range []string{"", "1a", "a-b", "a.b", "title\n"} {
		if scalarPathName.MatchString(rejected) {
			t.Errorf("%q should be rejected", rejected)
		}
	}
}

func TestParameterCondition(t *testing.T) {
	match := parameterCondition.Exec("  i.organizationId = :org ")
	if match == nil {
		t.Fatal("expected a match")
	}
	qualifier, hasQualifier := match.Group(1)
	column, _ := match.Group(2)
	parameter, _ := match.Group(3)
	if !hasQualifier || qualifier != "i" || column != "organizationId" || parameter != "org" {
		t.Errorf("groups = %q %q %q (qualified %v)", qualifier, column, parameter, hasQualifier)
	}
	bare := parameterCondition.Exec("organizationId=:org")
	if bare == nil {
		t.Fatal("expected a bare match")
	}
	if _, hasQualifier := bare.Group(1); hasQualifier {
		t.Error("a bare column has no qualifier group")
	}
	if parameterCondition.Exec("organizationId IN (:org)") != nil || parameterCondition.Exec("a.b.c = :x") != nil {
		t.Error("only a single `alias.field = :name` comparison matches")
	}
}

func TestScopeTableOf(t *testing.T) {
	scan := &rule.Scan{Policy: &rule.Policy{Data: map[string]json.RawMessage{
		"mongooseScopes": json.RawMessage(`{"Invoice":{"field":"organizationId","from":"./auth","export":"requireOrg"},"Broken":null}`),
		"nullScopes":     json.RawMessage(`null`),
	}}}
	table := scopeTableOf(scan, mongooseScopes, "mongooseScopes")
	if !table.hasOwn("Invoice") || table.hasOwn("Broken") || table.hasOwn("toString") {
		t.Fatalf("table = %v", table)
	}
	scope := table["Invoice"]
	if scope.Field != "organizationId" || scope.From != "./auth" || scope.Export != "requireOrg" {
		t.Errorf("scope = %+v", scope.ScopePolicy)
	}
	if got := scope.policy.String("field"); got != "organizationId" {
		t.Errorf("policy field = %q", got)
	}
	if scopeTableOf(scan, prismaScopes, "missingScopes") != nil || scopeTableOf(scan, prismaScopes, "nullScopes") != nil {
		t.Error("an absent or null setting is undefined")
	}
}

func TestSliceFrom(t *testing.T) {
	items := []int{1, 2, 3}
	if got := sliceFrom(items, 0); len(got) != 3 {
		t.Errorf("slice(0) = %v", got)
	}
	if got := sliceFrom(items, 3); len(got) != 0 {
		t.Errorf("slice(3) = %v", got)
	}
	if got := sliceFrom(items, 7); len(got) != 0 {
		t.Errorf("slice(7) = %v", got)
	}
}
