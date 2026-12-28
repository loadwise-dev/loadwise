package coreboundary

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestJsonCloneIsNotOutsideData(t *testing.T) {
	const file = "clone.ts"
	project := testprogram.New(t, map[string]string{file: `declare const state: any, req: any, text: string;
export const copied = JSON.parse(JSON.stringify(state)).user.name;
export const parsed = JSON.parse(text).user.name;
const alias = JSON.parse(JSON.stringify(state)); export const viaAlias = alias.user.name;
export const copiedBody = JSON.parse(JSON.stringify(req.body)).user.name;
`})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "reliability")
	var lines []int
	for _, finding := range CheckBoundaryAccess(context, file) {
		lines = append(lines, finding.Line())
	}
	if want := []int{3, 5}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}
