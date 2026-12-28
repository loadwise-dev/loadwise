package schema

import (
	"reflect"
	"testing"
)

func TestMigrationEventsDropColumnsInTemplates(t *testing.T) {
	want := []migrationDropColumns{{table: "b", columns: []string{"y"}}}
	for _, source := range []string{
		"await queryRunner.query(`ALTER TABLE \"b\" DROP COLUMN \"y\"`);\n",
		"await queryRunner.query(`ALTER TABLE \"a\" ADD COLUMN \"x\" text`)\nawait queryRunner.query(`ALTER TABLE \"b\" DROP COLUMN \"y\"`)\n",
	} {
		var dropped []migrationDropColumns
		for _, event := range migrationEvents(source, "Migration.ts") {
			if event.dropColumns != nil {
				dropped = append(dropped, *event.dropColumns)
			}
		}
		if !reflect.DeepEqual(dropped, want) {
			t.Errorf("%q: %+v", source, dropped)
		}
	}
}

func TestNormalizeExpressionKeepsACastsOwnParentheses(t *testing.T) {
	if got := normalizeExpression("((created_at)::date)"); got != "(created_at)::date" {
		t.Errorf("normalizeExpression = %q", got)
	}
}
