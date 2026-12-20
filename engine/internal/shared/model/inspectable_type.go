// Port of lib/security/types/inspectable-type.ts.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"

// InspectableType is a type seen through the compiler members rules probe beyond the shared surface; on typescript-go
// they are the methods and accessors of *checker.Type (ObjectFlags, Target, IsUnionOrIntersection, ...).
type InspectableType = *checker.Type
