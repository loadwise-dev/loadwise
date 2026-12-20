// Package migrations ports the migration rules of lib/performance/migrations: the per-unit annotation of
// operations.ts and the PostgreSQL, MySQL and SQLite rule modules. Extraction (SQL text, query literals and schema
// builders to operations) is not ported; a replay starts from the operations the exporter recorded after extraction.
package migrations

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

type textKind uint8

const (
	undefinedText textKind = iota
	nullText
	stringText
)

// text is a JavaScript value that is a string, null or undefined. The zero value is undefined (an absent property).
type text struct {
	kind  textKind
	value string
}

func someText(value string) text { return text{kind: stringText, value: value} }

var nullValue = text{kind: nullText}

func (t *text) UnmarshalJSON(data []byte) error {
	if bytes.Equal(data, []byte("null")) {
		*t = nullValue
		return nil
	}
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	*t = someText(value)
	return nil
}

func (t text) isString() bool { return t.kind == stringText }
func (t text) nullish() bool  { return t.kind != stringText }
func (t text) truthy() bool   { return t.kind == stringText && t.value != "" }

// String is the value in a template literal: "null" and "undefined" for the other two.
func (t text) String() string {
	switch t.kind {
	case stringText:
		return t.value
	case nullText:
		return "null"
	}
	return "undefined"
}

// or is `t ?? fallback`.
func (t text) or(fallback string) string {
	if t.isString() {
		return t.value
	}
	return fallback
}

// jsonValue is the value for JSON.stringify: undefined is left out by the caller, null is nil.
func (t text) jsonValue() any {
	if t.isString() {
		return t.value
	}
	return nil
}

func (t text) is(value string) bool { return t.kind == stringText && t.value == value }

// number is a JavaScript number or undefined.
type number struct {
	set   bool
	value float64
}

func (n *number) UnmarshalJSON(data []byte) error {
	if bytes.Equal(data, []byte("null")) {
		*n = number{}
		return nil
	}
	n.set = true
	return json.Unmarshal(data, &n.value)
}

// same is ===, with undefined equal only to undefined.
func (n number) same(other number) bool {
	return n.set == other.set && (!n.set || n.value == other.value)
}

// or is `n ?? fallback`.
func (n number) or(fallback number) number {
	if n.set {
		return n
	}
	return fallback
}

const dynamicPlaceholderPrefix = "__bpc_dynamic_"

func containsPlaceholder(value text) bool {
	return value.isString() && strings.Contains(value.value, dynamicPlaceholderPrefix)
}

func stringify(value any) string {
	return jskit.JSONStringify(value)
}

func jsNumber(value float64) string {
	return jskit.NumberToString(value)
}
