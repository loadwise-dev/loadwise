package fix

import (
	"fmt"
	"path/filepath"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
	"github.com/loadwise-dev/loadwise/engine/internal/syntaxops"
)

var typeScriptFile = regexp.MustCompile(`(?i)\.[cm]?tsx?$`)

// newTypeErrors says by file which type error the candidate texts add to those of the originals, also in the files
// that import an edited one. A file the check could not run for goes to unchecked with the reason.
func (r *run) newTypeErrors(originals *jskit.Map[string, *string], candidates *jskit.Map[string, string]) (*jskit.Map[string, string], error) {
	found := jskit.NewMap[string, string]()
	if !slices.ContainsFunc(candidates.Keys(), typeScriptFile.MatchString) {
		return found, nil
	}
	directory, err := filepath.Abs(r.directory)
	if err != nil {
		return nil, err
	}
	request := syntaxops.TypeRequest{Directory: directory, Originals: map[string]*string{}, Candidates: map[string]*string{},
		Order: candidates.Keys(), Run: r.types}
	originals.Each(func(file string, text *string) { request.Originals[file] = text })
	candidates.Each(func(file, text string) { request.Candidates[file] = &text })
	report, err := syntaxops.CheckTypes(request)
	if err != nil {
		return nil, err
	}
	for _, skipped := range report.Unchecked {
		r.unchecked[skipped.File] = skipped.Message
	}
	for _, introduced := range report.Errors {
		found.Set(introduced.File, introduced.Message)
	}
	return found, nil
}

// checkTypes compares the staged texts with what earlier passes accepted, so an error those removed cannot return
// unnoticed. An error in a file only this batch edits is added to the refusals. The result is an error that no single
// fix of the batch can be blamed for: one in a file it does not edit, or that an earlier pass also edited.
//
// watched are unchanged files to check even though nothing in the batch edits them; own, when set, are the files whose
// errors are described as those of the batch itself.
func (r *run) checkTypes(updates []fixwrite.Edit, refusals *jskit.Map[string, string], watched *jskit.Map[string, string], own map[string]bool) (string, error) {
	originals, candidates := jskit.NewMap[string, *string](), jskit.NewMap[string, string]()
	add := func(file, text string) {
		if !candidates.Has(file) {
			candidates.Set(file, text)
			originals.Set(file, &text)
		}
	}
	r.texts.Each(add)
	watched.Each(add)
	edited := map[string]bool{}
	for _, update := range updates {
		if !originals.Has(update.File) {
			originals.Set(update.File, update.Before)
		}
		candidates.Set(update.File, *update.After)
		edited[update.File] = true
	}
	if own == nil {
		own = edited
	}
	introduced, err := r.newTypeErrors(originals, candidates)
	if err != nil {
		return "", err
	}
	earlierError, sharedError := "", ""
	introduced.Each(func(file, diagnostic string) {
		reason := fmt.Sprintf("%s: these fixes would introduce a type error in an earlier staged edit (%s)", file, diagnostic)
		if own[file] || watched.Has(file) {
			reason = fmt.Sprintf("%s: the fix would introduce a type error (%s), so it was not applied", file, diagnostic)
		}
		switch {
		case !edited[file]:
			if earlierError == "" {
				earlierError = reason
			}
			return
		case r.texts.Has(file) && sharedError == "":
			sharedError = reason
		}
		refusals.Set(file, reason)
	})
	if earlierError != "" {
		return earlierError, nil
	}
	return sharedError, nil
}
