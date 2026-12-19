// Package model holds the type-only TypeScript files of Loadwise (lib/*/types/*.ts and parts of lib/shared/types.ts)
// and the types hoisted out of other units so that unit packages never import each other cyclically.
//
// Mapping conventions: a TypeScript interface becomes a struct with the exported TypeScript field names; a string
// literal union becomes a string type with constants; an optional number is a pointer, an optional string or boolean
// is its zero value unless the empty value is meaningful (then a pointer); `T | undefined` and `T | null` on required
// fields are pointers; Map, Set and Record are jskit.Map and jskit.Set so insertion order is kept; TypeScript nodes
// are *ast.Node; Finding is *rule.Finding.
package model
