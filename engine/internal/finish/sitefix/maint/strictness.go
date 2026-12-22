package maint

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/quality"
)

const strictnessRule = "tsconfig-strict-disabled"

// strictTypeChecking is the strictness preview of buildFix in cli/site-fix.ts, for the root tsconfig.json only.
func (r *run) strictTypeChecking(input sitefix.Input) *sitefix.Result {
	if input.File.Name != "tsconfig.json" {
		return nil
	}
	// The file may be gone or be a link since the scan; that leaves no fix.
	root := r.options.Project.Root()
	if info, err := observed.Lstat(r.paths().Resolve(root, root, input.File.Name)); err != nil || !info.Mode().IsRegular() {
		return nil
	}
	line, _ := input.Finding.Number("line")
	column, _ := input.Finding.Number("column")
	preview, ok := quality.StrictnessPreview(root, input.File.Absolute, input.File.Text, line, column)
	if !ok {
		return nil
	}
	return &sitefix.Result{
		Edits:          []sitefix.Edit{{Start: preview.Start, End: preview.End, NewText: "true"}},
		RequiresReview: true,
		OmitWhyComment: true,
		Note:           preview.Note,
	}
}
