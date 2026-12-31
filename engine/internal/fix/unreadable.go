// Package fix is `loadwise fix`: it selects, checks and writes the edits a scan generated.
package fix

import (
	"errors"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

// SkippedFile is a file a run left alone, in the shape the checkers report one.
type SkippedFile struct{ File, Reason string }

// Object is the file as the JSON report lists it.
func (skipped SkippedFile) Object() *jsv.Object {
	return jsv.NewObject(jsv.Member{Key: "file", Value: skipped.File}, jsv.Member{Key: "reason", Value: skipped.Reason})
}

// Refusal is a finding whose fix was not applied, and why.
type Refusal struct {
	Finding *jsv.Object
	Reason  string
}

// Readable is a run's findings after the files that cannot be edited were taken out.
type Readable struct {
	Findings []*jsv.Object
	// Refused holds the findings whose fix touches a skipped file. A fix is applied whole or not at all.
	Refused []Refusal
	Skipped []SkippedFile
}

// WithoutInvalidText takes out every fix that touches a file that is not UTF-8: such a file is never written, and the
// other fixes go on. Findings without a fix stay, since nothing is written for them. read is the project's file
// access; its other failures are left to the step that applies the fix, which reports them with their own rules.
func WithoutInvalidText(findings []*jsv.Object, read func(file string) (string, error)) Readable {
	// The empty reason stands for a file that can be read.
	reasons := map[string]string{}
	var result Readable
	invalidReason := func(file string) string {
		if reason, known := reasons[file]; known {
			return reason
		}
		reason := ""
		_, err := read(file)
		var invalid *fixwrite.InvalidTextError
		if errors.As(err, &invalid) {
			reason = invalid.Error()
			result.Skipped = append(result.Skipped, SkippedFile{file, reason})
		}
		reasons[file] = reason
		return reason
	}
	for _, finding := range findings {
		reason := ""
		for _, file := range changedFiles(finding) {
			// Every file is asked about, so a fix that touches two such files names both.
			if found := invalidReason(file); reason == "" {
				reason = found
			}
		}
		if reason == "" {
			result.Findings = append(result.Findings, finding)
		} else {
			result.Refused = append(result.Refused, Refusal{finding, reason})
		}
	}
	return result
}

func changedFiles(finding *jsv.Object) []string {
	generated := finding.Object("fix")
	if generated == nil {
		return nil
	}
	changes, _ := generated.Array("changes")
	files := make([]string, 0, len(changes))
	for _, item := range changes {
		if change, ok := item.(*jsv.Object); ok {
			files = append(files, change.Str("file"))
		}
	}
	return files
}
