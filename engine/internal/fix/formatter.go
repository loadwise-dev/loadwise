package fix

// Port of formatUpdates and formatRanges of lib/shared/fix: the changed rows of a run, formatted by the project's own
// formatter or, without one, given the file's own style.

import (
	"context"
	"maps"
	"os"
	"path/filepath"

	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
)

const missingFormatterNote = "For project formatting, install Prettier or configure a local Biome installation and set LOADWISE_ALLOW_BIOME=1."

// ProjectFormatter formats with the project's Prettier, which node runs, or its Biome. note receives what the user has
// to know.
func ProjectFormatter(node string, note func(string)) Formatter {
	return func(directory string, files []EditedFile) (Formatted, error) {
		formatted := Formatted{map[string]string{}, map[string]edit.ShownHunk{}}
		var pending []formattedFile
		var requests []formatFile
		for _, update := range files {
			if !javaScriptFile.MatchString(update.File) {
				continue
			}
			file := formattedFile{file: update.File, text: *update.After}
			var originalRows []string
			if update.Before != nil {
				originalRows = edit.SplitRows(*update.Before)
			}
			file.originalRows = originalRows
			file.segments = edit.SegmentsOf(len(originalRows), update.Hunks)
			file.beforeRowsOf = func(segment edit.Segment, originalRow int) []string {
				first := min(originalRow, len(originalRows))
				return originalRows[first:min(first+segment.OriginalLength, len(originalRows))]
			}
			pending = append(pending, file)
			if ranges := edit.RangesOf(file.segments); len(ranges) > 0 {
				requests = append(requests, formatFile{update.File, file.text, ranges})
			}
		}
		results := formatRanges(requests, resolved(directory), node, note)
		for _, file := range pending {
			text, segments, err := file.format(results[file.file])
			if err != nil {
				return formatted, err
			}
			if text != file.text {
				formatted.Texts[file.file] = text
				maps.Copy(formatted.Hunks, edit.OwnedHunks(segments, file.originalRows, edit.SplitRows(text)))
			}
		}
		return formatted, nil
	}
}

type formattedFile struct {
	file, text   string
	originalRows []string
	segments     []edit.Segment
	// beforeRowsOf are the rows a written segment replaced, given the original row it starts at.
	beforeRowsOf func(segment edit.Segment, originalRow int) []string
}

// format is the final text and which rows of it each change owns.
func (file formattedFile) format(result formatResult) (string, []edit.Segment, error) {
	switch {
	case result.deltas != nil:
		return result.steps[0], edit.Resized(file.segments, result.deltas), nil
	case len(result.steps) > 0:
		return result.steps[len(result.steps)-1], edit.FollowSteps(file.segments, file.text, result.steps), nil
	}
	regions := edit.StyleRegions(file.segments, file.beforeRowsOf)
	text, err := inFileStyle(styledFile{file.file, file.text, regions})
	return text, file.segments, err
}

// formatRanges are the results by file; a file without one has no formatter.
func formatRanges(files []formatFile, root, node string, note func(string)) map[string]formatResult {
	results := map[string]formatResult{}
	if len(files) == 0 {
		return results
	}
	ctx, cancel := context.WithTimeout(context.Background(), formatTimeout)
	defer cancel()
	var others []formatFile
	for _, input := range files {
		if os.Getenv(allowBiomeVariable) == "1" {
			if biome := projectBiome(filepath.Dir(input.file), root); biome != nil {
				results[input.file] = biome.format(ctx, input)
				continue
			}
		}
		others = append(others, input)
	}
	if len(others) == 0 {
		return results
	}
	formatted, loaded, err := formatWithPrettier(others, root, node)
	switch {
	case err != nil:
		note("Could not format applied fixes: " + err.Error())
	case !loaded && len(results) == 0:
		note(missingFormatterNote)
	}
	maps.Copy(results, formatted)
	return results
}
