package migrations

import (
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/pgquery"
)

type extractionCase struct {
	Dialect    string            `json:"dialect"`
	File       string            `json:"file"`
	Text       string            `json:"text"`
	Golden     string            `json:"golden"`
	Operations []json.RawMessage `json:"operations"`
}

func operationFields() map[string]bool {
	fields := map[string]bool{}
	kind := reflect.TypeOf(migrationOperation{})
	for index := range kind.NumField() {
		if tag, ok := kind.Field(index).Tag.Lookup("json"); ok {
			fields[strings.Split(tag, ",")[0]] = true
		}
	}
	return fields
}

// TestExtractSQLTextEqualsNode compares with testdata/extraction_cases.json, written by testdata/generate.mjs from the
// operations the JavaScript extractSqlText returned in the migration goldens. Every recorded property must be one the
// Go operation holds, and every held value must match.
func TestExtractSQLTextEqualsNode(t *testing.T) {
	if err := pgquery.Load(); err != nil {
		t.Skip("libpg-query.wasm is not embedded: run node scripts/go-engine/build.mjs first")
	}
	content, err := os.ReadFile("testdata/extraction_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []extractionCase
	if err := json.Unmarshal(content, &cases); err != nil {
		t.Fatal(err)
	}
	known := operationFields()
	compared, defaults := 0, 0
	defer func() {
		t.Logf("compared %d operations of %d texts, %d with a default expression", compared, len(cases), defaults)
		if compared == 0 || defaults == 0 {
			t.Error("the cases compare no operation or no default expression")
		}
	}()
	for _, expected := range cases {
		extraction, err := extractSQLText(expected.Text, expected.Dialect, expected.File)
		if err != nil {
			t.Errorf("%s: %v", expected.Golden, err)
			continue
		}
		if len(extraction.operations) != len(expected.Operations) {
			t.Errorf("%s: %d operations, want %d", expected.Golden, len(extraction.operations), len(expected.Operations))
			continue
		}
		for index, raw := range expected.Operations {
			var properties map[string]json.RawMessage
			if err := json.Unmarshal(raw, &properties); err != nil {
				t.Fatal(err)
			}
			for property := range properties {
				if !known[property] {
					t.Errorf("%s: operation %d records %q, which the Go operation does not hold", expected.Golden, index, property)
				}
			}
			var want migrationOperation
			if err := json.Unmarshal(raw, &want); err != nil {
				t.Fatal(err)
			}
			got := *extraction.operations[index]
			got.position = 0
			compared++
			if want.DefaultExpression != nil {
				defaults++
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s: operation %d\n got %s\nwant %s", expected.Golden, index, describe(got), describe(want))
			}
		}
	}
}

func describe(operation migrationOperation) string {
	text := fmt.Sprintf("%+v", operation)
	if operation.DefaultExpression != nil {
		text += fmt.Sprintf(" default=%+v", *operation.DefaultExpression)
	}
	if operation.Type != nil {
		text += fmt.Sprintf(" type=%+v", *operation.Type)
	}
	return text
}
