package migrations

import (
	"testing"
)

func TestBuilderTableNamedByConstant(t *testing.T) {
	extraction, err := extractCodeFile(`const TABLE = 'accounts';
export async function up(knex) {
  await knex.schema.alterTable(TABLE, (table) => { table.dropColumn('last'); });
  await drop(knex, 'sessions');
}
async function drop(knex, name) { await knex.schema.dropTable(name); }
`, "migrations/001.ts", "mysql")
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, unit := range extraction.units {
		for _, operation := range unit.operations {
			got = append(got, operation.Kind+" "+operation.Table.String())
		}
	}
	want := []string{"drop-column accounts", "drop-table sessions"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("operations = %q, want %q", got, want)
	}
}
