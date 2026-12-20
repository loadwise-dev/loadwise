// Port of lib/shared/analysis/thenable-type.ts.
package coresyntaxast

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// IsThenableType is typescript-eslint's no-floating-promises test, by type rather than by name: every member of the
// type has a `then` and awaiting it yields something else, so a Prisma or Knex thenable counts and `any` does not.
func IsThenableType(thenableType *checker.Type, typeChecker *checker.Checker) bool {
	members := unionMembers(thenableType)
	if len(members) == 0 {
		return false
	}
	for _, member := range members {
		if !isThenableMember(member, typeChecker) {
			return false
		}
	}
	return true
}

// MayBeThenableType: a security guard must have finished before the value it checks is used, so a result that is only
// sometimes a promise, such as `boolean | Promise<boolean>`, is as untrustworthy as one that always is.
func MayBeThenableType(thenableType *checker.Type, typeChecker *checker.Checker) bool {
	for _, member := range unionMembers(thenableType) {
		if isThenableMember(member, typeChecker) {
			return true
		}
	}
	return false
}

func unionMembers(unionType *checker.Type) []*checker.Type {
	if unionType.IsUnion() {
		return unionType.Types()
	}
	return []*checker.Type{unionType}
}

func isThenableMember(member *checker.Type, typeChecker *checker.Checker) bool {
	if typeChecker.GetPropertyOfType(member, "then") == nil {
		return false
	}
	awaited := typeChecker.LoadwiseGetAwaitedType(member)
	return awaited != nil && awaited != member
}
