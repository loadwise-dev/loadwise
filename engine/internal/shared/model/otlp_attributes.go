// Port of lib/performance/types/otlp-attributes.ts.
package model

import "github.com/microsoft/typescript-go/loadwise/internal/jskit"

// OtlpArrayValue is the `arrayValue` member of an OTLP value.
type OtlpArrayValue struct {
	Values []OtlpValue
}

// OtlpValue is one OTLP attribute value; exporters set exactly one member (a nil pointer is an absent member).
// Integers arrive as numbers or decimal strings: IntValue and DoubleValue hold a float64 or a string.
type OtlpValue struct {
	StringValue *string
	IntValue    any
	BoolValue   *bool
	DoubleValue any
	ArrayValue  *OtlpArrayValue
}

// OtlpAttributes are the validated attributes of a span or resource, by key.
type OtlpAttributes = *jskit.Map[string, OtlpValue]

// OtlpStatus is the `status` member of a span.
type OtlpStatus struct {
	Code *int
}

// OtlpObservedSpan is the span members the duplicate-read check inspects. The nano timestamps are unvalidated JSON
// values (nil when absent).
type OtlpObservedSpan struct {
	Status            *OtlpStatus
	StartTimeUnixNano any
	EndTimeUnixNano   any
}

// DuplicateReadGroup is the repeated-span group a duplicate read belongs to.
type DuplicateReadGroup struct {
	TraceID      string
	ParentSpanID string
	System       string
	Count        int
}
