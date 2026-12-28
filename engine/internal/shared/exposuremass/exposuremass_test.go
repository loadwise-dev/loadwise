package exposuremass

import (
	"slices"
	"testing"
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
