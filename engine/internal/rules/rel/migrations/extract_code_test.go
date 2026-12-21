package migrations

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/pgquery"
)

type codeExtractionCase struct {
	Golden           string `json:"golden"`
	Dialect          string `json:"dialect"`
	File             string `json:"file"`
	Text             string `json:"text"`
	Framework        string `json:"framework"`
	HelpersTruncated bool   `json:"helpersTruncated"`
	Units            []struct {
		InTransaction bool              `json:"inTransaction"`
		Operations    []json.RawMessage `json:"operations"`
	} `json:"units"`
}

// TestExtractCodeFileEqualsNode compares with testdata/code_extraction_cases.json, written by testdata/generate.mjs
// from what the JavaScript extractCodeFile returns for the migration modules of the goldens and of code_modules.mjs.
func TestExtractCodeFileEqualsNode(t *testing.T) {
	if err := pgquery.Load(); err != nil {
		t.Skip("libpg-query.wasm is not embedded: run node scripts/go-engine/build.mjs first")
	}
	content, err := os.ReadFile("testdata/code_extraction_cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []codeExtractionCase
	if err := json.Unmarshal(content, &cases); err != nil {
		t.Fatal(err)
	}
	known := operationFields()
	compared := 0
	defer func() {
		t.Logf("compared %d operations of %d modules", compared, len(cases))
		if compared == 0 {
			t.Error("the cases compare no operation")
		}
	}()
	for _, expected := range cases {
		extraction, err := extractCodeFile(expected.Text, expected.File, expected.Dialect)
		if err != nil {
			t.Errorf("%s: %v", expected.Golden, err)
			continue
		}
		if extraction.framework != expected.Framework || extraction.helpersTruncated != expected.HelpersTruncated {
			t.Errorf("%s: framework %q truncated %v, want %q %v", expected.Golden, extraction.framework,
				extraction.helpersTruncated, expected.Framework, expected.HelpersTruncated)
		}
		if len(extraction.units) != len(expected.Units) {
			t.Errorf("%s: %d units, want %d", expected.Golden, len(extraction.units), len(expected.Units))
			continue
		}
		for unitIndex, unit := range expected.Units {
			got := extraction.units[unitIndex]
			if got.inTransaction != unit.InTransaction {
				t.Errorf("%s: unit %d inTransaction %v", expected.Golden, unitIndex, got.inTransaction)
			}
			if len(got.operations) != len(unit.Operations) {
				t.Errorf("%s: unit %d has %d operations, want %d", expected.Golden, unitIndex, len(got.operations), len(unit.Operations))
				for _, operation := range got.operations {
					t.Logf("  got %s", describe(*operation))
				}
				continue
			}
			for index, raw := range unit.Operations {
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
				operation := *got.operations[index]
				operation.position = 0
				compared++
				if !reflect.DeepEqual(operation, want) {
					t.Errorf("%s: unit %d operation %d\n got %s\nwant %s", expected.Golden, unitIndex, index, describe(operation), describe(want))
				}
			}
		}
	}
}

// The quote ends at the line break or the end of the file, where the text between the quotes is empty.
func TestExtractCodeFileReadsAnUnterminatedString(t *testing.T) {
	for _, ending := range []string{"", "\n", "\n)}}"} {
		text := "exports.up = function (queryRunner) { queryRunner.query('" + ending
		if _, err := extractCodeFile(text, "migrations/001.js", "mysql"); err != nil {
			t.Errorf("%q: %v", ending, err)
		}
	}
}
