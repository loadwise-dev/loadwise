package finish

import (
	"encoding/json"
	"math"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// FromRule preserves the Node bridge's key order and own undefined properties.
// Plans travel separately and must never appear in the report JSON.
func FromRule(finding *rule.Finding) (*jsv.Object, error) {
	object := jsv.NewObject()
	if err := copyRuleProperties(&finding.Object, true, object.Set); err != nil {
		return nil, err
	}
	if finding.Plans != nil {
		if err := copyRuleProperties(finding.Plans, false, object.SetSymbol); err != nil {
			return nil, err
		}
	}
	return object, nil
}

func copyRuleProperties(source *rule.Object, keepUndefined bool, set func(string, jsv.Value)) error {
	for _, key := range source.Keys() {
		raw, defined := source.Get(key)
		if !utf8.ValidString(key) {
			key = string([]rune(key))
		}
		if !defined {
			if keepUndefined {
				set(key, jsv.Undefined)
			}
			continue
		}
		value, err := fromRuleProperty(raw)
		if err != nil {
			return err
		}
		if marker, ok := value.(*jsv.Object); keepUndefined && ok && marker.Len() == 1 && marker.Get("$undefined") == true {
			value = jsv.Undefined
		}
		set(key, value)
	}
	return nil
}

// Most arrays are lists of ordered objects. Leave nested slices to encoding/json
// so that even a self-referential slice is rejected rather than recursed forever.
func fromRuleProperty(value any) (jsv.Value, error) {
	items, array := value.([]any)
	if !array {
		return fromRuleValue(value)
	}
	if items == nil {
		return nil, nil
	}
	result := make([]any, len(items))
	for index, item := range items {
		converted, err := fromRuleValue(item)
		if err != nil {
			return nil, err
		}
		result[index] = converted
	}
	return result, nil
}

func fromRuleValue(value any) (jsv.Value, error) {
	switch typed := value.(type) {
	case nil, bool:
		return value, nil
	case int:
		return float64(typed), nil
	case float64:
		if !math.IsInf(typed, 0) && !math.IsNaN(typed) {
			return typed, nil
		}
	case string:
		if utf8.ValidString(typed) {
			return typed, nil
		}
	case *rule.Object:
		if typed == nil {
			return nil, nil
		}
		object := jsv.NewObject()
		return object, copyRuleProperties(typed, false, object.Set)
	}
	// Retain encoding/json's wire semantics for typed payloads and custom marshalers.
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	return jsv.Parse(string(encoded))
}
