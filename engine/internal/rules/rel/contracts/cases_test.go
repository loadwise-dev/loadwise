package contracts

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type recordedFinding struct {
	RuleID  string `json:"ruleId"`
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Message string `json:"message"`
	File    string `json:"file"`
	Side    string `json:"side"`
}

// recordedCase is one recorded run of the contract check (see testdata/README.md).
type recordedCase struct {
	Name         string            `json:"name"`
	Directory    string            `json:"directory"`
	Before       map[string]string `json:"before"`
	After        map[string]string `json:"after"`
	ScannedFiles int               `json:"scannedFiles"`
	Incomplete   bool              `json:"incomplete"`
	Findings     []recordedFinding `json:"findings"`
	Stderr       []string          `json:"stderr"`
}

func decodedFiles(t *testing.T, encoded map[string]string) map[string]string {
	t.Helper()
	files := map[string]string{}
	for name, content := range encoded {
		decoded, err := base64.StdEncoding.DecodeString(content)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = string(decoded)
	}
	return files
}

// reported is a finding as `rel contracts` prints it.
func reported(t *testing.T, report *Report) []recordedFinding {
	t.Helper()
	findings := []recordedFinding{}
	for _, finding := range report.Findings {
		data, err := finding.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		var found recordedFinding
		if err := json.Unmarshal(data, &found); err != nil {
			t.Fatal(err)
		}
		if found.Side == "old" {
			found.Message += fmt.Sprintf(" (removed; line %d is in the version at HEAD)", found.Line)
		}
		found.Side = ""
		findings = append(findings, found)
	}
	return findings
}

func TestCheckMatchesRecordedCases(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "cases.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []recordedCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, recorded := range cases {
		t.Run(recorded.Name, func(t *testing.T) {
			t.Parallel()
			before, after := decodedFiles(t, recorded.Before), decodedFiles(t, recorded.After)
			root := committedProject(t, before)
			for name := range before {
				if _, kept := after[name]; !kept {
					if err := os.Remove(filepath.Join(root, filepath.FromSlash(name))); err != nil {
						t.Fatal(err)
					}
				}
			}
			writeFiles(t, root, after)
			directory := filepath.Join(root, filepath.FromSlash(recorded.Directory))
			report, err := Check(directory, "HEAD", everyFile)
			if err != nil {
				t.Fatal(err)
			}
			if found := reported(t, report); !slices.Equal(found, recorded.Findings) {
				t.Errorf("findings:\n got %+v\nwant %+v", found, recorded.Findings)
			}
			// A message can hold a line break; both sides are compared line by line.
			printed := strings.ReplaceAll(strings.Join(report.Stderr, "\n"), directory+string(filepath.Separator), "<root>/")
			stderr := slices.DeleteFunc(strings.Split(printed, "\n"), func(line string) bool { return line == "" })
			if !slices.Equal(stderr, recorded.Stderr) {
				t.Errorf("stderr:\n got %q\nwant %q", stderr, recorded.Stderr)
			}
			if report.ScannedFiles != recorded.ScannedFiles || report.Incomplete != recorded.Incomplete {
				t.Errorf("%d compared, incomplete %v; want %d, %v", report.ScannedFiles, report.Incomplete, recorded.ScannedFiles, recorded.Incomplete)
			}
		})
	}
}
