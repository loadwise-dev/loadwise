// Package jsv holds JavaScript values the way the finisher's reports need them: objects keep their keys in insertion
// order, so a report rebuilt in Go serializes byte for byte like JSON.stringify of the same JavaScript object.
//
// A Value is one of: nil (null), Undefined, bool, float64, string, []any (an array) or *Object.
package jsv

import (
	"maps"
	"math"
)

// Value is a JavaScript value; see the package comment for the Go types it holds.
type Value = any

type undefined struct{}

// Undefined is JavaScript's undefined: JSON.stringify leaves it out of objects and writes null in arrays.
var Undefined Value = undefined{}

// IsUndefined reports whether value is Undefined.
func IsUndefined(value Value) bool {
	_, ok := value.(undefined)
	return ok
}

// Member is one property of an Object.
type Member struct {
	Key   string
	Value Value
}

// Object is a plain JavaScript object: string keys in insertion order. Most of the finisher's objects are small and
// looked up by a linear scan; a large one (a report keyed by file) gets a key index.
// symbols holds unserialized engine metadata (such as errorCausePlan) that behaves like JS symbol properties.
type Object struct {
	members []Member
	byKey   map[string]int
	symbols map[string]Value
}

// SetSymbol attaches an unserialized symbol-keyed value to the object.
func (o *Object) SetSymbol(key string, value Value) {
	if o == nil {
		return
	}
	if o.symbols == nil {
		o.symbols = make(map[string]Value)
	}
	o.symbols[key] = value
}

// GetSymbol returns an unserialized symbol-keyed value previously attached with SetSymbol.
func (o *Object) GetSymbol(key string) (Value, bool) {
	if o == nil || o.symbols == nil {
		return nil, false
	}
	v, ok := o.symbols[key]
	return v, ok
}

const indexedSize = 24

// NewObject returns an object with the given members, in order. A repeated key keeps its first position and its last
// value, as in an object literal.
func NewObject(members ...Member) *Object {
	object := &Object{members: make([]Member, 0, len(members))}
	for _, member := range members {
		object.Set(member.Key, member.Value)
	}
	return object
}

func (o *Object) index(key string) int {
	if o.byKey != nil {
		if index, ok := o.byKey[key]; ok {
			return index
		}
		return -1
	}
	for index := range o.members {
		if o.members[index].Key == key {
			return index
		}
	}
	return -1
}

func (o *Object) reindex() {
	if len(o.members) < indexedSize {
		o.byKey = nil
		return
	}
	o.byKey = make(map[string]int, len(o.members))
	for index, member := range o.members {
		o.byKey[member.Key] = index
	}
}

// Len is the number of keys.
func (o *Object) Len() int { return len(o.members) }

// Members returns the properties in order. The slice is the object's own; do not modify it.
func (o *Object) Members() []Member { return o.members }

// Keys returns the keys in order.
func (o *Object) Keys() []string {
	keys := make([]string, len(o.members))
	for index, member := range o.members {
		keys[index] = member.Key
	}
	return keys
}

// Has is Object.hasOwn(o, key).
func (o *Object) Has(key string) bool { return o.index(key) >= 0 }

// Get returns the value of key, or Undefined when the object has no such key.
func (o *Object) Get(key string) Value {
	if index := o.index(key); index >= 0 {
		return o.members[index].Value
	}
	return Undefined
}

// Set is `o[key] = value`: a new key goes last, an existing one keeps its position.
func (o *Object) Set(key string, value Value) {
	if index := o.index(key); index >= 0 {
		o.members[index].Value = value
		return
	}
	o.members = append(o.members, Member{Key: key, Value: value})
	switch {
	case o.byKey != nil:
		o.byKey[key] = len(o.members) - 1
	case len(o.members) >= indexedSize:
		o.reindex()
	}
}

// Delete is `delete o[key]`.
func (o *Object) Delete(key string) {
	if index := o.index(key); index >= 0 {
		o.members = append(o.members[:index], o.members[index+1:]...)
		if o.byKey != nil {
			o.reindex()
		}
	}
}

// Clone is `{ ...o }`: a shallow copy.
func (o *Object) Clone() *Object {
	copied := &Object{members: append([]Member(nil), o.members...), symbols: maps.Clone(o.symbols)}
	copied.reindex()
	return copied
}

// String returns the value of key when it is a string.
func (o *Object) String(key string) (string, bool) {
	text, ok := o.Get(key).(string)
	return text, ok
}

// Str returns the string value of key, or "" when it is missing or not a string.
func (o *Object) Str(key string) string {
	text, _ := o.Get(key).(string)
	return text
}

// Number returns the value of key when it is a number.
func (o *Object) Number(key string) (float64, bool) {
	number, ok := o.Get(key).(float64)
	return number, ok
}

// Int returns the value of key when it is an integral number.
func (o *Object) Int(key string) (int, bool) {
	number, ok := o.Get(key).(float64)
	if !ok || number != math.Trunc(number) || math.IsInf(number, 0) {
		return 0, false
	}
	return int(number), true
}

// Bool returns the value of key when it is a boolean.
func (o *Object) Bool(key string) (bool, bool) {
	flag, ok := o.Get(key).(bool)
	return flag, ok
}

// Object returns the value of key when it is an object.
func (o *Object) Object(key string) *Object {
	object, _ := o.Get(key).(*Object)
	return object
}

// Array returns the value of key when it is an array.
func (o *Object) Array(key string) ([]any, bool) {
	array, ok := o.Get(key).([]any)
	return array, ok
}

// Truthy is JavaScript's Boolean(value).
func Truthy(value Value) bool {
	switch typed := value.(type) {
	case nil, undefined:
		return false
	case bool:
		return typed
	case float64:
		return typed != 0 && !math.IsNaN(typed)
	case string:
		return typed != ""
	}
	return true
}

// Nullish reports whether value is null or undefined, the values `??` replaces.
func Nullish(value Value) bool {
	switch value.(type) {
	case nil, undefined:
		return true
	}
	return false
}
