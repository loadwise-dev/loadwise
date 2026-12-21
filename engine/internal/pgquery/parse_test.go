package pgquery

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

type parseCase struct {
	Query  string  `json:"query"`
	Tree   *string `json:"tree"`
	Error  *string `json:"error"`
	Cursor *int    `json:"cursor"`
}

// jsonTokens is the token stream of a JSON text with numbers as float64, so texts that JSON.parse reads alike compare
// equal (key order included) however their numbers and escapes are spelled.
func jsonTokens(t *testing.T, text string) []any {
	t.Helper()
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	tokens := []any{}
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return tokens
		}
		if err != nil {
			t.Fatalf("invalid JSON %q: %v", text, err)
		}
		if number, ok := token.(json.Number); ok {
			value, err := strconv.ParseFloat(string(number), 64)
			if err != nil {
				t.Fatalf("number %q: %v", number, err)
			}
			token = value
		}
		tokens = append(tokens, token)
	}
}

// requireWasm skips a test in a checkout where build.mjs has not copied the WASM from node_modules (the CI job that runs
// go test without npm install); the release build fails without it.
func requireWasm(t *testing.T) {
	t.Helper()
	if _, err := wasmFiles.ReadFile(wasmPath); err != nil {
		t.Skip("libpg-query.wasm is not embedded: run node scripts/go-engine/build.mjs first")
	}
}

// TestParseSyncEqualsNode compares with testdata/cases.json, written by testdata/generate.mjs from npm libpg-query.
func TestParseSyncEqualsNode(t *testing.T) {
	requireWasm(t)
	content, err := os.ReadFile("testdata/cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []parseCase
	if err := json.Unmarshal(content, &cases); err != nil {
		t.Fatal(err)
	}
	for _, expected := range cases {
		tree, err := ParseSync(expected.Query)
		if expected.Tree != nil {
			if err != nil {
				t.Errorf("%q: unexpected error %v", expected.Query, err)
				continue
			}
			if !reflect.DeepEqual(jsonTokens(t, tree), jsonTokens(t, *expected.Tree)) {
				t.Errorf("%q: tree\n%s\nwant\n%s", expected.Query, tree, *expected.Tree)
			}
			continue
		}
		if err == nil {
			t.Errorf("%q: parsed, want error %q", expected.Query, *expected.Error)
			continue
		}
		if err.Error() != *expected.Error {
			t.Errorf("%q: error %q, want %q", expected.Query, err.Error(), *expected.Error)
		}
		var sqlError *SqlError
		hasCursor := errors.As(err, &sqlError)
		if hasCursor != (expected.Cursor != nil) || (hasCursor && sqlError.Cursor != *expected.Cursor) {
			t.Errorf("%q: cursor %v (SqlError %v), want %v", expected.Query, sqlError, hasCursor, expected.Cursor)
		}
	}
}

// A query whose parse needs more than the initial 40 MB heap grows the memory, and the instance keeps working.
func TestParseGrowsHeap(t *testing.T) {
	requireWasm(t)
	if err := Load(); err != nil {
		t.Fatal(err)
	}
	inst, err := shared.acquire()
	if err != nil {
		t.Fatal(err)
	}
	defer shared.release(inst)
	before := inst.memory.Size()
	var query bytes.Buffer
	query.WriteString("SELECT ")
	const columns = 40000
	for index := range columns {
		if index > 0 {
			query.WriteString(", ")
		}
		query.WriteString("column_" + strconv.Itoa(index))
	}
	text, err := inst.parseSync(query.String())
	if err != nil {
		t.Fatal(err)
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatal(err)
	}
	statements, _ := result["stmts"].([]any)
	if len(statements) != 1 {
		t.Fatalf("got %d statements", len(statements))
	}
	if after := inst.memory.Size(); after <= before {
		t.Errorf("memory did not grow: %d -> %d", before, after)
	}
	if _, err := inst.parseSync("SELECT 1"); err != nil {
		t.Fatal(err)
	}
}

func TestIsLoadedAfterLoad(t *testing.T) {
	requireWasm(t)
	if err := Load(); err != nil {
		t.Fatal(err)
	}
	if !IsLoaded() {
		t.Error("IsLoaded is false after Load")
	}
}
