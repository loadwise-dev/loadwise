// Port of the SyntaxKind numbers used by lib/maintainability/quality/duplicates.ts.
package analysis

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// Each run starts where the pinned typescript-go enum and TypeScript 6.0.3
// SyntaxKind stop increasing in lockstep. Keep new Go-only kinds outside the
// TypeScript 6 range so distinct syntax never gets the same digest marker.
var duplicateKinds = func() [ast.KindCount]uint16 {
	const firstExtra = 359 // TypeScript 6 SyntaxKind.Count
	runs := []struct {
		start  ast.Kind
		number uint16
	}{
		{ast.KindUnknown, 0},
		{ast.KindConflictMarkerTrivia, 7},
		{ast.KindImmediateKeyword, firstExtra},
		{ast.KindInferKeyword, 140},
		{ast.KindPropertyAssignment, 304},
		{ast.KindJSDocTypeExpression, 310},
		{ast.KindJSDocAllType, 313},
		{ast.KindJSDocNullableType, 315},
		{ast.KindJSDocVariadicType, 319},
		{ast.KindJSDoc, 321},
		{ast.KindJSDocDeprecatedTag, 332},
		{ast.KindJSDocPublicTag, 334},
		{ast.KindJSDocParameterTag, 342},
		{ast.KindJSTypeAliasDeclaration, firstExtra + 1},
		{ast.KindNotEmittedStatement, 354},
		{ast.KindPartiallyEmittedExpression, 356},
		{ast.KindSyntheticReferenceExpression, 358},
		{ast.KindNotEmittedTypeElement, 355},
	}
	var kinds [ast.KindCount]uint16
	for i, run := range runs {
		end := ast.KindCount
		if i+1 < len(runs) {
			end = runs[i+1].start
		}
		for kind := run.start; kind < end; kind++ {
			kinds[kind] = run.number + uint16(kind-run.start)
		}
	}
	return kinds
}()

func ts6Kind(kind ast.Kind) uint16 {
	return duplicateKinds[kind]
}
