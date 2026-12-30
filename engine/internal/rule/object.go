package rule

import (
	"bytes"
	"encoding/json"
)

// Object is a JSON object that keeps its keys in the order they were first set, as a JavaScript object does. Node
// prints what it parses in that order, so a finding built with the same sequence of assignments as the TypeScript rule
// serialises byte for byte the same.
type Object struct {
	keys   []string
	values map[string]any
}

type undefinedValue struct{}

// Undefined is JavaScript's undefined as a property value: the key keeps its place and JSON output leaves it out.
var Undefined = undefinedValue{}

func NewObject() *Object {
	return &Object{values: map[string]any{}}
}

// Set assigns a property. A key that exists keeps its position, as `object.key = value` does.
func (o *Object) Set(key string, value any) *Object {
	if _, exists := o.values[key]; !exists {
		o.keys = append(o.keys, key)
	}
	o.values[key] = value
	return o
}

// SetIf assigns the property only when the condition holds, as `...(condition && { key: value })` does.
func (o *Object) SetIf(condition bool, key string, value any) *Object {
	if condition {
		o.Set(key, value)
	}
	return o
}

// Assign copies every property of source in its order, as Object.assign(target, source) and `{ ...source }` do.
func (o *Object) Assign(source *Object) *Object {
	if source == nil {
		return o
	}
	for _, key := range source.keys {
		o.Set(key, source.values[key])
	}
	return o
}

// Get returns the property and whether the key exists with a value other than Undefined.
func (o *Object) Get(key string) (any, bool) {
	value, exists := o.values[key]
	if !exists || value == Undefined {
		return nil, false
	}
	return value, true
}

// String returns a string property, or "" when it is absent or not a string.
func (o *Object) String(key string) string {
	text, _ := o.values[key].(string)
	return text
}

// Int returns an integer property, or 0 when it is absent or not an integer.
func (o *Object) Int(key string) int {
	number, _ := o.values[key].(int)
	return number
}

func (o *Object) Delete(key string) {
	if _, exists := o.values[key]; !exists {
		return
	}
	delete(o.values, key)
	for index, known := range o.keys {
		if known == key {
			o.keys = append(o.keys[:index], o.keys[index+1:]...)
			return
		}
	}
}

func (o *Object) Keys() []string {
	return o.keys
}

// Clone copies the object one level deep, as `{ ...object }` does.
func (o *Object) Clone() *Object {
	return NewObject().Assign(o)
}

// undefinedMarker stands on the wire for a key whose value is undefined. JSON has no undefined, and leaving the key out
// would lose its position: when Node assigns the key later (contextualReason after the scan), it has to land where the
// TypeScript rule declared it. Node turns the marker back into undefined.
const undefinedMarker = `{"$undefined":true}`

// MarshalJSON writes the object as JSON.stringify does: keys in order, undefined values left out.
func (o *Object) MarshalJSON() ([]byte, error) {
	return o.marshal(false)
}

// marshal writes the object; keepUndefined writes an undefined value as undefinedMarker instead of leaving it out.
func (o *Object) marshal(keepUndefined bool) ([]byte, error) {
	var buffer bytes.Buffer
	buffer.WriteByte('{')
	first := true
	for _, key := range o.keys {
		value := o.values[key]
		if value == Undefined && !keepUndefined {
			continue
		}
		if !first {
			buffer.WriteByte(',')
		}
		first = false
		if err := writeKey(&buffer, key); err != nil {
			return nil, err
		}
		buffer.WriteByte(':')
		if value == Undefined {
			buffer.WriteString(undefinedMarker)
			continue
		}
		if err := writeJSON(&buffer, value); err != nil {
			return nil, err
		}
	}
	buffer.WriteByte('}')
	return buffer.Bytes(), nil
}

// Finding keys are usually plain ASCII. Let encoding/json handle every key
// that might need escaping or UTF-8 repair.
func writeKey(buffer *bytes.Buffer, key string) error {
	for index := 0; index < len(key); index++ {
		character := key[index]
		if character < ' ' || character > '~' || character == '"' || character == '\\' {
			return writeJSON(buffer, key)
		}
	}
	buffer.WriteByte('"')
	buffer.WriteString(key)
	buffer.WriteByte('"')
	return nil
}

// writeJSON encodes without HTML escaping; Node parses the text either way, and plain text is easier to read in dumps.
func writeJSON(buffer *bytes.Buffer, value any) error {
	encoder := json.NewEncoder(buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return err
	}
	buffer.Truncate(buffer.Len() - 1) // Encode ends with a newline.
	return nil
}
