package fix

// One-line notes around a fix run.

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// stagedTemporaryName matches the staged copies of fixwrite.WriteBatch and its claims on their targets, also under the
// names earlier versions gave those.
var stagedTemporaryName = regexp.MustCompile(
	`^\.loadwise-(?:[\da-f]{8}(?:-[\da-f]{4}){3}-[\da-f]{12}\.tmp|[\da-f]{64}\.reversal-(?:active|\d+-[\da-f-]{36})\.lock)$`)

const maxListedReasons = 3

// typeCheckSkippedNote names only files that are written: trials also check edits that were later refused.
func (r *run) typeCheckSkippedNote(updates []fixwrite.Edit) string {
	var reasons []string
	for _, update := range updates {
		if reason, found := r.unchecked[update.File]; found && !slices.Contains(reasons, reason) {
			reasons = append(reasons, reason)
		}
	}
	if len(reasons) == 0 {
		return ""
	}
	listed := strings.Join(reasons[:min(len(reasons), maxListedReasons)], "; ")
	if more := len(reasons) - maxListedReasons; more > 0 {
		listed += fmt.Sprintf("; and %d more", more)
	}
	return "Type check skipped, so these edits were not checked for new type errors: " + listed + "."
}

// leftoverTemporaryNote names what an interrupted run left beside the files about to be written.
func leftoverTemporaryNote(updates []fixwrite.Edit) string {
	var leftovers, folders []string
	for _, update := range updates {
		folder := filepath.Dir(update.File)
		if slices.Contains(folders, folder) {
			continue
		}
		folders = append(folders, folder)
		// A folder that cannot be listed, such as one the run is about to make, holds nothing to name.
		entries, _ := os.ReadDir(folder)
		for _, entry := range entries {
			if stagedTemporaryName.MatchString(entry.Name()) {
				leftovers = append(leftovers, "  "+filepath.Join(folder, entry.Name()))
			}
		}
	}
	if len(leftovers) == 0 {
		return ""
	}
	return "Found temporary files from an interrupted Loadwise run. They may hold original file content and were left in place:\n" +
		strings.Join(leftovers, "\n")
}
