package exposuremass

import (
	"slices"
	"testing"

	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

func TestSignatureProvider(t *testing.T) {
	if provider, ok := SignatureProvider("Stripe-Signature"); !ok || provider != "Stripe" {
		t.Fatalf("got %q %v", provider, ok)
	}
	if provider, ok := SignatureProvider("X-Hub-Signature-256"); !ok || provider != "GitHub" {
		t.Fatalf("got %q %v", provider, ok)
	}
	if _, ok := SignatureProvider("authorization"); ok {
		t.Fatal("authorization has no provider")
	}
}

func TestFamilyOf(t *testing.T) {
	cases := map[string]family{
		"":                  "",
		"drizzle-orm":       familyDrizzle,
		"drizzle-orm/pg":    familyDrizzle,
		"drizzle-orm-extra": "",
		"@mikro-orm/core":   familyMikroOrm,
		"mysql":             familyMysql,
		"mysql2/promise":    familyMysql,
		"mysql3":            "",
		"knex":              familyKnex,
		"postgres":          familyPostgres,
		"constructor":       "",
	}
	for module, expected := range cases {
		if got := familyOf(module); got != expected {
			t.Errorf("familyOf(%q) = %q, want %q", module, got, expected)
		}
	}
}

func TestPostgresWriteContext(t *testing.T) {
	matching := []string{"insert into users ", "INSERT INTO users as u ", "update users set ", "update only users u set ", "update users as u set"}
	for _, text := range matching {
		if !postgresWriteContext.Test(text) {
			t.Errorf("%q should match", text)
		}
	}
	for _, text := range []string{"select * from users where id = ", "insert into users values ("} {
		if postgresWriteContext.Test(text) {
			t.Errorf("%q should not match", text)
		}
	}
}

func TestObjectPlaceholderPositions(t *testing.T) {
	cases := map[string][]int{
		"INSERT INTO t SET ?":                                    {0},
		"UPDATE t SET ? WHERE id = ?":                            {0},
		"SELECT '?' FROM t WHERE a = ? AND b = ?":                {},
		"INSERT INTO t (a) VALUES (?) ON DUPLICATE KEY UPDATE ?": {1},
		"UPDATE t SET ?? = ?":                                    {},
	}
	for text, expected := range cases {
		got := objectPlaceholderPositions(text)
		if !slices.Equal(got, expected) && !(len(got) == 0 && len(expected) == 0) {
			t.Errorf("objectPlaceholderPositions(%q) = %v, want %v", text, got, expected)
		}
	}
}

func TestDefaultHidingReasonUnregisteredRuleShows(t *testing.T) {
	finding := rule.NewFinding("a.ts", 1, 1, "not-a-registered-rule", "message")
	if reason, ok := DefaultHidingReason(finding); ok {
		t.Fatalf("unregistered rule hidden: %q", reason)
	}
}

func TestDefaultHidingReasonAdmittedAndHidden(t *testing.T) {
	admitted := rule.NewFinding("a.ts", 1, 1, "unreachable-code", "message")
	if _, ok := DefaultHidingReason(admitted); ok {
		t.Fatal("admitted rule hidden")
	}
	reviewFirst := rule.NewFinding("a.ts", 1, 1, "node-callback-api", "message")
	if reason, ok := DefaultHidingReason(reviewFirst); !ok || reason != reviewFirstReason {
		t.Fatalf("review-first rule: %q %v", reason, ok)
	}
	secret := rule.NewFinding("a.ts", 1, 1, "hardcoded-secret", "message").
		Set("confidence", "confirmed").Set("confidenceReason", ProviderTokenEvidence)
	if _, ok := DefaultHidingReason(secret); ok {
		t.Fatal("factual confirmation hidden")
	}
	unconfirmed := rule.NewFinding("a.ts", 1, 1, "hardcoded-secret", "message")
	if reason, ok := DefaultHidingReason(unconfirmed); !ok || reason != UnprovenRuleReason {
		t.Fatalf("unproven rule: %q %v", reason, ok)
	}
}
