package lwconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

const scopeEntry = `{"field":"organizationId","from":"@app/auth","export":"requireOrg"}`

func TestTheOrmScopeSectionsAreAcceptedAndMalformedEntriesRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "policy.json")
	load := func(content string) error {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := LoadQueryPolicy(path)
		return err
	}
	for _, section := range []string{"typeormScopes", "sequelizeScopes", "mongooseScopes", "mongodbScopes", "mikroOrmScopes", "knexScopes"} {
		if err := load(`{"` + section + `":{"Invoice":` + scopeEntry + `}}`); err != nil {
			t.Errorf("%s: %v", section, err)
		}
		if err := load(`{"` + section + `":{"Invoice":{"field":"organizationId"}}}`); err == nil || !strings.Contains(err.Error(), "Invalid") {
			t.Errorf("%s: an entry without a source is not refused: %v", section, err)
		}
	}
	if err := load(`{"knexScopes":{"billing.invoice":` + scopeEntry + `}}`); err != nil {
		t.Errorf("a schema-qualified table: %v", err)
	}
	if err := load(`{"knexScopes":{"billing.invoice.invalid":` + scopeEntry + `}}`); err == nil {
		t.Error("a doubly qualified table is accepted")
	}

	drizzle := func(field, from string) string {
		return `{"drizzleScopes":{"invoices":{"tableFrom":` + jskit.JSONStringify(from) + `,"field":` + jskit.JSONStringify(field) +
			`,"from":"@app/auth","export":"tenant"}}}`
	}
	for _, field := range []string{"tenantId", "org-id", "جهة", "AND", "OR", "NOT"} {
		if err := load(drizzle(field, "@app/schema")); err != nil {
			t.Errorf("field %s: %v", field, err)
		}
	}
	for _, invalid := range []string{
		`{"drizzleScopes":null}`, `{"drizzleScopes":{}}`, drizzle("tenantId", "./schema"),
		`{"drizzleScopes":{"invoices":{"field":"tenantId","from":"@app/auth","export":"tenant"}}}`,
		`{"drizzleScopes":{"invoices":{"tableFrom":"@app/schema","table":"unexpected","field":"tenantId","from":"@app/auth","export":"tenant"}}}`,
	} {
		if load(invalid) == nil {
			t.Errorf("%s is accepted", invalid)
		}
	}
}
