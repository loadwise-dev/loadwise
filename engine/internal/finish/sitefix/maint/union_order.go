package maint

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// checkedTypeText prints a checker type for a fix. TypeScript lists union members in type-id order and typescript-go
// by kind and name, so a type that prints a union is used only when both orders provably agree for every union in
// it; any other makes the fix undecided (see Options.Undecided).
func checkedTypeText(typeChecker *checker.Checker, t *checker.Type, enclosing *ast.Node, flags checker.TypeFormatFlags) string {
	text, ordered := orderedTypeText(typeChecker, t, enclosing, flags)
	if !ordered {
		panic(undecidedTypeOrder{})
	}
	return text
}

// orderedTypeText is the text checkedTypeText prints, and false when TypeScript could list the members of a union in
// it in another order. The two texts then differ only in that order, so they have the same length and lines, and a
// union member that holds `any`, `import(` or `...` holds it in both.
func orderedTypeText(typeChecker *checker.Checker, t *checker.Type, enclosing *ast.Node, flags checker.TypeFormatFlags) (string, bool) {
	text := typeChecker.TypeToStringEx(t, enclosing, flags, nil)
	ordered := !strings.Contains(text, "|") || (&unionOrder{typeChecker, enclosing, flags}).agrees(t, text, 0)
	return text, ordered
}

// Kinds whose union order the two checkers share. Both print null and then undefined last. Before them the order is
// string, number, bigint and boolean: TypeScript creates those intrinsics in that order, and typescript-go sorts them
// by these flags. One further member sorts after all of them in both, since TypeScript creates it later and
// typescript-go gives it a larger sort flag; two further members can sort differently.
const (
	nullableFlags  = checker.TypeFlagsNull | checker.TypeFlagsUndefined
	primitiveFlags = checker.TypeFlagsString | checker.TypeFlagsNumber | checker.TypeFlagsBigInt
	// maxUnionOrderDepth bounds the walk through nested types.
	maxUnionOrderDepth = 6
)

type unionOrder struct {
	checker   *checker.Checker
	enclosing *ast.Node
	flags     checker.TypeFormatFlags
}

func (u *unionOrder) print(t *checker.Type) string {
	return u.checker.TypeToStringEx(t, u.enclosing, u.flags, nil)
}

// agrees reports whether TypeScript prints t as typescript-go printed it (text): every union in it, at any depth the
// walk reaches, is one unionOrderAgrees accepts.
func (u *unionOrder) agrees(t *checker.Type, text string, depth int) bool {
	if !strings.Contains(text, "|") {
		return true
	}
	if depth > maxUnionOrderDepth || t.Alias() != nil {
		return false
	}
	if t.Flags()&checker.TypeFlagsUnion != 0 {
		return u.unionAgrees(t, text, depth)
	}
	if t.Flags()&checker.TypeFlagsObject == 0 {
		return false
	}
	switch objectFlags := t.ObjectFlags(); {
	case objectFlags&checker.ObjectFlagsReference != 0:
		// Arrays, tuples and generic references print their type arguments.
		for _, argument := range u.checker.GetTypeArguments(t) {
			if !u.agrees(argument, u.print(argument), depth+1) {
				return false
			}
		}
		return true
	case objectFlags&checker.ObjectFlagsAnonymous != 0 && objectFlags&checker.ObjectFlagsMapped == 0:
		// Object literal and function types print their members.
		if len(u.checker.GetIndexInfosOfType(t)) > 0 {
			return false
		}
		for _, property := range u.checker.GetPropertiesOfType(t) {
			propertyType := u.checker.GetTypeOfSymbol(property)
			if !u.agrees(propertyType, u.print(propertyType), depth+1) {
				return false
			}
		}
		for _, kind := range []checker.SignatureKind{checker.SignatureKindCall, checker.SignatureKindConstruct} {
			for _, signature := range u.checker.GetSignaturesOfType(t, kind) {
				if signature.ThisParameter() != nil {
					return false
				}
				for _, parameter := range signature.Parameters() {
					parameterType := u.checker.GetTypeOfSymbol(parameter)
					if !u.agrees(parameterType, u.print(parameterType), depth+1) {
						return false
					}
				}
				returnType := u.checker.GetReturnTypeOfSignature(signature)
				if !u.agrees(returnType, u.print(returnType), depth+1) {
					return false
				}
			}
		}
		return true
	}
	return false
}

// unionAgrees reports whether the union t prints the same in both: its members are the primitives above, null,
// undefined and at most one other type whose own unions agree, and text is exactly those members in order.
func (u *unionOrder) unionAgrees(t *checker.Type, text string, depth int) bool {
	var parts []string
	var other *checker.Type
	booleans := 0
	var null, undefined bool
	for _, member := range t.Types() {
		switch memberFlags := member.Flags(); {
		case memberFlags&checker.TypeFlagsNull != 0:
			null = true
		case memberFlags&checker.TypeFlagsUndefined != 0:
			undefined = true
		case memberFlags&checker.TypeFlagsBooleanLiteral != 0 && memberFlags&checker.TypeFlagsEnumLiteral == 0:
			booleans++
			if booleans == 2 {
				parts = append(parts, "boolean")
			}
		case memberFlags&primitiveFlags != 0 && memberFlags&^primitiveFlags == 0:
			parts = append(parts, u.print(member))
		default:
			if other != nil {
				return false
			}
			other = member
		}
	}
	// A lone true or false prints as itself and sorts like any other literal.
	if booleans == 1 {
		return false
	}
	otherText := ""
	if other != nil {
		otherFlags := other.Flags()
		// typescript-go sorts every enum-like member by the enum flag, and void before string.
		if otherFlags&(checker.TypeFlagsEnumLiteral|checker.TypeFlagsEnum|checker.TypeFlagsVoid|nullableFlags) != 0 ||
			otherFlags <= checker.TypeFlagsBigInt {
			return false
		}
		// Literal and symbol members sort before boolean in typescript-go and after it in TypeScript.
		if booleans == 2 && otherFlags < checker.TypeFlagsNonPrimitive {
			return false
		}
		otherText = u.print(other)
		if !u.agrees(other, otherText, depth+1) {
			return false
		}
		parts = append(parts, otherText)
	}
	if null {
		parts = append(parts, "null")
	}
	if undefined {
		parts = append(parts, "undefined")
	}
	if strings.Join(parts, " | ") == text {
		return true
	}
	// A function type is parenthesized inside the union.
	if other == nil {
		return false
	}
	for index, part := range parts {
		if part == otherText {
			parts[index] = "(" + part + ")"
		}
	}
	return strings.Join(parts, " | ") == text
}
