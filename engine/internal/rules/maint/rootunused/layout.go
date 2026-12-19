// Port of lib/maintainability/architecture/layout.ts.
package rootunused

import (
	"path"
	"strconv"
	"strings"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

// thrownError is an `Error` the TypeScript throws. It travels as a panic, as a throw in a rule does.
type thrownError struct {
	message string
}

func (thrown *thrownError) Error() string {
	return thrown.message
}

func throwError(message string) {
	panic(&thrownError{message: message})
}

// isDriveOrRootedPath is /^[a-z]:|^[/\\]/i on the text (the i flag does not widen [a-z] beyond ASCII letters).
func isDriveOrRootedPath(value string) bool {
	if value == "" {
		return false
	}
	first := value[0]
	if first == '/' || first == '\\' {
		return true
	}
	isLetter := (first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z')
	return isLetter && len(value) > 1 && value[1] == ':'
}

// relativePath validates a project-relative path; value is the unknown the TS receives.
func relativePath(value any, label string) string {
	text, isString := value.(string)
	if !isString || jskit.Trim(text) == "" || isDriveOrRootedPath(text) || strings.Contains(text, "\x00") {
		throwError(label + " must be a project-relative path.")
	}
	// path.Clean agrees with posix normalize except that normalize keeps a trailing slash, which is removed next.
	normalized := strings.TrimSuffix(path.Clean(system.NormalizeSlashes(text)), "/")
	if normalized == ".." || strings.HasPrefix(normalized, "../") {
		throwError(label + " points outside the project.")
	}
	return normalized
}

type configuredPlacement struct {
	suffix string
	under  []string
}

// underFolders is rule.under when it is an array, with each entry as the unknown the TS passes to relativePath.
func underFolders(under any) ([]any, bool) {
	switch folders := under.(type) {
	case []any:
		return folders, true
	case []string:
		converted := make([]any, len(folders))
		for index, folder := range folders {
			converted[index] = folder
		}
		return converted, true
	}
	return nil, false
}

// CheckPlacement is checkPlacement; a null rule entry is a nil pointer.
func CheckPlacement(files []string, rules []*model.PlacementRule) []*rule.Finding {
	// `placement must be an array.` cannot arise: the Go parameter is a slice.
	if len(rules) == 0 {
		return []*rule.Finding{}
	}
	suffixes := jskit.NewSet[string]()
	configured := make([]configuredPlacement, 0, len(rules))
	for index, placement := range rules {
		label := "placement[" + strconv.Itoa(index) + "]"
		var suffixValue, underValue any
		if placement != nil {
			suffixValue, underValue = placement.Suffix, placement.Under
		}
		suffix, isString := suffixValue.(string)
		if !isString || jskit.Trim(suffix) == "" || strings.ContainsAny(suffix, "/\\\x00") {
			throwError(label + ".suffix must be a nonempty filename suffix.")
		}
		if suffixes.Has(suffix) {
			throwError(label + " duplicates placement suffix " + suffix + ".")
		}
		suffixes.Add(suffix)
		folders, isArray := underFolders(underValue)
		if !isArray || len(folders) == 0 {
			throwError(label + ".under must list one or more project folders.")
		}
		under := make([]string, len(folders))
		for position, folder := range folders {
			under[position] = relativePath(folder, label+".under")
		}
		configured = append(configured, configuredPlacement{suffix: suffix, under: under})
	}
	jskit.SortStable(configured, func(left, right configuredPlacement) int {
		return jskit.Length(right.suffix) - jskit.Length(left.suffix)
	})

	findings := []*rule.Finding{}
	for _, file := range files {
		relative := relativePath(file, "Placement source")
		name := path.Base(relative)
		var match *configuredPlacement
		for position := range configured {
			if strings.HasSuffix(name, configured[position].suffix) {
				match = &configured[position]
				break
			}
		}
		if match == nil {
			continue
		}
		directory := path.Dir(relative)
		placed := false
		for _, folder := range match.under {
			if folder == "." || directory == folder || strings.HasPrefix(directory, folder+"/") {
				placed = true
				break
			}
		}
		if placed {
			continue
		}
		findings = append(findings, rule.NewFinding(file, 1, 1, "file-placement",
			"The project places files ending in "+
				match.suffix+
				" under "+
				strings.Join(match.under, " or ")+
				". Files outside that folder are harder to find and break the project layout. Move this file there and update imports that reference its old path."))
	}
	return findings
}
