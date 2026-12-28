package ormprisma

import "testing"

func TestCodeMigrationsWithSeparateTableCreations(t *testing.T) {
	t.Run("two code files each creating the same table do not duplicate each other", func(t *testing.T) {
		reported := coexistenceFindings(t, map[string]string{
			"migrations/baseline.ts": "export const BASELINE = `\nCREATE TABLE items (\n  tenant text NOT NULL,\n  scope text NOT NULL,\n  code bigint NOT NULL\n);\nALTER TABLE ONLY items\n  ADD CONSTRAINT items_code_key UNIQUE (code);\nALTER TABLE ONLY items\n  ADD CONSTRAINT items_pkey PRIMARY KEY (tenant, scope);\n`;\n",
			"migrations/feature.ts":  "export const FEATURE = `\nCREATE TABLE items (\n  tenant text NOT NULL,\n  scope text NOT NULL,\n  code bigint NOT NULL UNIQUE,\n  PRIMARY KEY (tenant, scope)\n);\n`;\n",
		})
		if len(reported) != 0 {
			t.Errorf("got %v, want no findings", reported)
		}
	})

	t.Run("duplicate constraint added in a second code migration stays visible", func(t *testing.T) {
		reported := coexistenceFindings(t, map[string]string{
			"migrations/001.ts": "export const INIT = `CREATE TABLE items (id int PRIMARY KEY, code text UNIQUE);`;\n",
			"migrations/002.ts": "export const DUP = `CREATE UNIQUE INDEX items_code_idx ON items (code);`;\n",
		})
		if len(reported) != 1 {
			t.Errorf("got %v, want 1 finding", reported)
		}
	})

	t.Run("code migration with down handler before up stays visible", func(t *testing.T) {
		reported := coexistenceFindings(t, map[string]string{
			"migrations/001.ts": "export function down() { return `DROP TABLE items;`; }\nexport function up() { return `CREATE TABLE items (id int PRIMARY KEY, code text UNIQUE);`; }\n",
			"migrations/002.ts": "export function down() { return `CREATE TABLE items (id int PRIMARY KEY, code text);`; }\nexport function up() { return `CREATE UNIQUE INDEX items_code_idx ON items (code);`; }\n",
		})
		if len(reported) != 1 {
			t.Errorf("got %v, want 1 finding", reported)
		}
	})

	t.Run("code migration with const arrow down handler before up stays visible", func(t *testing.T) {
		reported := coexistenceFindings(t, map[string]string{
			"migrations/001.ts": "export const down = async () => `DROP TABLE items;`;\nexport const up = async () => `CREATE TABLE items (id int PRIMARY KEY, code text UNIQUE);`;\n",
			"migrations/002.ts": "export const down = async () => `CREATE TABLE items (id int PRIMARY KEY, code text);`;\nexport const up = async () => `CREATE UNIQUE INDEX items_code_idx ON items (code);`;\n",
		})
		if len(reported) != 1 {
			t.Errorf("got %v, want 1 finding", reported)
		}
	})
}
