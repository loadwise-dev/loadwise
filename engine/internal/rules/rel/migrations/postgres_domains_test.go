package migrations

import (
	"slices"
	"testing"
)

// PostgreSQL checks every row when a column gets a constrained domain as its type, and refuses a NOT NULL one without a
// value for the existing rows.
func TestColumnsOfConstrainedDomains(t *testing.T) {
	const (
		timeout = "SET lock_timeout = '1s'; "
		email   = timeout + "CREATE DOMAIN email AS text CHECK (VALUE LIKE '%@%');\n"
		filled  = timeout + "CREATE DOMAIN code AS text NOT NULL;\n"
		add     = "ALTER TABLE users ADD COLUMN c "
	)
	check, notNull := []string{"2:constraint-not-valid"}, []string{"2:not-null-without-default"}
	checkVerdicts(t, []verdictCase{
		{"a CHECK", "postgres", email + add + "email;", check},
		{"a CHECK with a default", "postgres", email + add + "email DEFAULT 'a@b';", check},
		{"NOT NULL", "postgres", filled + add + "code;", notNull},
		{"NOT NULL with a default", "postgres", filled + add + "code DEFAULT 'x';", check},
		{"NOT NULL with the default of the domain", "postgres", timeout + "CREATE DOMAIN code AS text DEFAULT 'x' NOT NULL;\n" + add + "code;", check},
		{"NOT NULL on the column too", "postgres", filled + add + "code NOT NULL;", notNull},
		{"another schema name", "postgres", timeout + "CREATE DOMAIN app.code AS text NOT NULL;\n" + add + "app.code;", notNull},
		{"a domain over a domain", "postgres", email + "CREATE DOMAIN work_email AS email; " + add + "work_email;", check},
		{"NOT NULL added later", "postgres", timeout + "CREATE DOMAIN code AS text; ALTER DOMAIN code SET NOT NULL;\n" + add + "code;", notNull},
		{"CHECK added later", "postgres", timeout + "CREATE DOMAIN code AS text; ALTER DOMAIN code ADD CONSTRAINT short CHECK (length(VALUE) < 9);\n" + add + "code;", check},
		{"renamed and moved", "postgres", filled + "ALTER DOMAIN code RENAME TO sku; ALTER DOMAIN sku SET SCHEMA app; " + add + "app.sku;", notNull},

		{"no constraints", "postgres", timeout + "CREATE DOMAIN code AS text DEFAULT 'x';\n" + add + "code;", []string{}},
		{"a new table", "postgres", email + "CREATE TABLE fresh (id int); ALTER TABLE fresh ADD c email;", []string{}},
		{"an array of the domain", "postgres", filled + add + "code[];", []string{}},
		{"the same name in another schema", "postgres", timeout + "CREATE DOMAIN app.code AS text NOT NULL;\n" + add + "other.code;", []string{}},
		{"NOT NULL dropped", "postgres", filled + "ALTER DOMAIN code DROP NOT NULL; " + add + "code;", []string{}},
		{"CHECK dropped", "postgres", timeout + "CREATE DOMAIN code AS text CONSTRAINT short CHECK (length(VALUE) < 9);\nALTER DOMAIN code DROP CONSTRAINT short; " + add + "code;", []string{}},
		{"domain replaced", "postgres", filled + "DROP DOMAIN code; CREATE DOMAIN code AS text; " + add + "code;", []string{}},
	})
}

func TestDomainOfAnEarlierMigration(t *testing.T) {
	requirePostgresParser(t)
	got := checkFolder(t, "postgres", map[string]string{
		"1.sql": "CREATE DOMAIN email AS text CHECK (VALUE LIKE '%@%');",
		"2.sql": "SET lock_timeout = '1s';\nALTER TABLE users ADD COLUMN c email;",
	})
	if want := []string{"2:constraint-not-valid"}; !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
