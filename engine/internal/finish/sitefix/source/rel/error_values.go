package rel

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	errorCauseNote  = "Confirm the error is meant to retain the original cause and all deployed runtimes support ErrorOptions."
	throwStringNote = "The caught value becomes an Error object. Review callers that compare the thrown value or check its type."
)

// errorCauseFix registers error-rethrown-without-cause in rel.Builders().
// Mirrors lib/reliability/site-fixes/error-values.ts addCause: uses the engine-attached
// errorCausePlan symbol (present only when supportsErrorOptions proved true for the file
// and the checker produced an edit) and checks that the source snapshot matches verbatim.
func errorCauseFix(input sitefix.Input) *sitefix.Result {
	if input.Finding == nil || input.File == nil {
		return nil
	}
	raw, ok := input.Finding.GetSymbol("errorCause")
	if !ok {
		return nil
	}
	plan, ok := raw.(*jsv.Object)
	if !ok || plan == nil {
		return nil
	}
	sourceText, okSource := plan.String("source")
	if !okSource || sourceText != input.File.Text {
		return nil
	}
	edit := plan.Object("edit")
	if edit == nil {
		return nil
	}
	start, okStart := edit.Int("start")
	end, okEnd := edit.Int("end")
	newText, okText := edit.String("text")
	if !okStart || !okEnd || !okText {
		return nil
	}
	// The plan counts UTF-16 units; edits are byte offsets.
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   tsx.ByteOffset(sourceText, start),
			End:     tsx.ByteOffset(sourceText, end),
			NewText: newText,
		}},
		RequiresReview: true,
		Note:           errorCauseNote,
	}
}

// ThrowStringFix is error-values.ts wrapThrownString. The checker attaches its plan only when the run asks for review
// fixes (--fix, or any output format but text). relative is path.relative(process.cwd(), file).
func ThrowStringFix(relative func(file string) string) sitefix.Builder {
	return func(input sitefix.Input) *sitefix.Result {
		if input.Finding == nil || input.File == nil {
			return nil
		}
		raw, _ := input.Finding.GetSymbol("throwString")
		plan, ok := raw.(*jsv.Object)
		if !ok || plan == nil {
			return nil
		}
		source, planned, edit := plan.Object("source"), plan.Object("snapshot"), plan.Object("edit")
		file := input.Finding.Str("file")
		if source == nil || planned == nil || edit == nil || file == "" || source.Str("text") != input.File.Text {
			return nil
		}
		start, startOK := edit.Int("start")
		end, endOK := edit.Int("end")
		names, namesOK := planned.Get("files").([]any)
		if !startOK || !endOK || !namesOK {
			return nil
		}
		snapshot := jsv.NewObject(jsv.Member{Key: "hash", Value: planned.Get("hash")})
		if membership := planned.Object("membership"); membership != nil {
			root := relative(membership.Str("root"))
			if root == "" {
				root = "."
			}
			snapshot.Set("membership", jsv.NewObject(jsv.Member{Key: "root", Value: root},
				jsv.Member{Key: "hash", Value: membership.Get("hash")}))
		}
		files := make([]any, len(names))
		for index, entry := range names {
			name, _ := entry.(string)
			if name == source.Str("fileName") {
				name = file
			}
			files[index] = relative(name)
		}
		snapshot.Set("files", files)
		return &sitefix.Result{
			Edits: []sitefix.Edit{{
				Start:   tsx.ByteOffset(input.File.Text, start),
				End:     tsx.ByteOffset(input.File.Text, end),
				NewText: edit.Str("text"),
			}},
			SourceSnapshot: snapshot,
			RequiresReview: true,
			Note:           throwStringNote,
		}
	}
}
