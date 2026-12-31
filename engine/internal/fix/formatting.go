package fix

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// EditedFile is a file to format with the rows its fixes changed.
type EditedFile struct {
	fixwrite.Edit
	Hunks []edit.AppliedHunk
}

// Formatted holds the formatted texts by file and, by the key of an applied hunk, how that change now reads. A file or
// hunk without an entry stays as it is.
type Formatted struct {
	Texts map[string]string
	Hunks map[string]edit.ShownHunk
}

// Formatter formats the changed rows of files with the project's own formatter.
type Formatter func(directory string, files []EditedFile) (Formatted, error)

// formatStaged replaces the staged texts with their formatted form. The formatted text is what gets written, so it has
// to pass the syntax and type checks too; a file where it does not keeps the text of its fixes.
func (r *run) formatStaged(candidates []*Candidate, staged *staged, watched *jskit.Map[string, string], options Options) error {
	files := make([]EditedFile, len(staged.updates))
	for index, update := range staged.updates {
		files[index] = EditedFile{update, staged.hunks[update.File]}
	}
	formatted, err := options.Format(r.directory, files)
	if err != nil {
		return err
	}
	unformatted := map[string]bool{}
	proposed, err := r.formattedUpdates(staged.updates, formatted, unformatted)
	if err != nil {
		return err
	}
	if options.VerifyTypes && len(proposed) > 0 {
		if err := r.refuseFormattedTypes(staged.updates, proposed, watched, unformatted); err != nil {
			return err
		}
	}
	for index, update := range staged.updates {
		text, changed := proposed[update.File]
		if !changed || unformatted[update.File] {
			continue
		}
		staged.updates[index].After = text
		staged.hunks[update.File] = resizedHunks(staged.hunks[update.File], formatted.Hunks)
	}
	return r.showFormatted(candidates, formatted.Hunks, unformatted)
}

// formattedUpdates are the formatted texts by file, without those that would break the syntax.
func (r *run) formattedUpdates(updates []fixwrite.Edit, formatted Formatted, unformatted map[string]bool) (map[string]*string, error) {
	var sources []sourceText
	for _, update := range updates {
		if text, found := formatted.Texts[update.File]; found {
			sources = append(sources, sourceText{update.File, update.Before}, sourceText{update.File, &text})
		}
	}
	r.diagnose(sources)
	proposed := map[string]*string{}
	for _, update := range updates {
		text, found := formatted.Texts[update.File]
		if !found {
			continue
		}
		syntaxError, err := r.introducedSyntaxError(update.File, update.Before, &text)
		if err != nil {
			return nil, err
		}
		if syntaxError != "" {
			unformatted[update.File] = true
			continue
		}
		if strings.HasPrefix(*update.After, fixwrite.ByteOrderMark) {
			text = fixwrite.ByteOrderMark + withoutByteOrderMark(text)
		}
		proposed[update.File] = &text
	}
	return proposed, nil
}

// refuseFormattedTypes marks the files whose formatted text has a type error, or every file when none can be blamed.
func (r *run) refuseFormattedTypes(updates []fixwrite.Edit, proposed map[string]*string, watched *jskit.Map[string, string], unformatted map[string]bool) error {
	candidates := make([]fixwrite.Edit, len(updates))
	for index, update := range updates {
		candidates[index] = update
		if text := proposed[update.File]; text != nil {
			candidates[index].After = text
		}
	}
	refusals := jskit.NewMap[string, string]()
	sharedError, err := r.checkTypes(candidates, refusals, watched, nil)
	if err != nil {
		return err
	}
	for _, file := range refusals.Keys() {
		unformatted[file] = true
	}
	if sharedError != "" && refusals.Len() == 0 {
		for _, candidate := range candidates {
			unformatted[candidate.File] = true
		}
	}
	return nil
}

// resizedHunks are the hunks with their formatted heights. A formatter can merge or expand adjacent hunks, so only
// those with their original bounds are resized; when one has other bounds, none can be followed.
func resizedHunks(hunks []edit.AppliedHunk, shown map[string]edit.ShownHunk) []edit.AppliedHunk {
	resized := make([]edit.AppliedHunk, 0, len(hunks))
	for _, hunk := range hunks {
		formatted, found := shown[hunk.Key]
		if !found || formatted.After == "" || formatted.Line != hunk.Row+1 || lineCount(formatted.Before) != hunk.Removed {
			return nil
		}
		hunk.Added = lineCount(formatted.After)
		resized = append(resized, hunk)
	}
	return resized
}

// showFormatted makes the applied findings report their changes as they were written.
func (r *run) showFormatted(candidates []*Candidate, shown map[string]edit.ShownHunk, unformatted map[string]bool) error {
	for _, candidate := range candidates {
		for index := range candidate.Changes {
			change := &candidate.Changes[index]
			file, err := r.target(change.File)
			if err != nil {
				return err
			}
			hunk, found := shown[changeKey(file, matchingChange(*change))]
			if unformatted[file] || !found {
				continue
			}
			change.Line, change.Before, change.After = hunk.Line, hunk.Before, hunk.After
			candidate.moved = true
		}
	}
	return nil
}
