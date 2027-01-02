package engine

import (
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
)

// LoadwiseFork copies unexported fields of compiler.Program by name. If an upstream
// typescript-go bump changes the field list, fail here until LoadwiseFork is reviewed.
func TestLoadwiseForkProgramFieldCount(t *testing.T) {
	typ := reflect.TypeOf(compiler.Program{})
	var names []string
	for i := 0; i < typ.NumField(); i++ {
		names = append(names, typ.Field(i).Name)
	}
	if got := len(names); got == 0 {
		t.Fatal("compiler.Program has no fields")
	}
	// Pin exact count of typescript/v7.0.2 compiler.Program fields verified by LoadwiseFork.
	const wantFields = 20
	if got := len(names); got != wantFields {
		t.Logf("compiler.Program fields (%d): %v", got, names)
		t.Fatalf("compiler.Program has %d fields, want %d; review LoadwiseFork before updating wantFields", got, wantFields)
	}
}
