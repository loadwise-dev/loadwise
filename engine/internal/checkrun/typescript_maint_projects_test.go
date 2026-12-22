package checkrun

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

type maintFinding struct {
	File       string  `json:"file"`
	RuleID     string  `json:"ruleId"`
	Line       int     `json:"line"`
	Column     int     `json:"column"`
	Contextual bool    `json:"contextual"`
	Changes    [][]any `json:"changes"`
}

// The projects are those the TypeScript maintainability tests built, with what the TypeScript CLI reported for each.
func TestMaintainabilityProjectsEqualTypescript(t *testing.T) {
	content, err := os.ReadFile("testdata/typescript_maint_projects.json")
	if err != nil {
		t.Fatal(err)
	}
	var projects []struct {
		Name     string
		Files    map[string]string
		Findings []maintFinding
	}
	if err := json.Unmarshal(content, &projects); err != nil {
		t.Fatal(err)
	}
	for _, project := range projects {
		t.Run(project.Name, func(t *testing.T) {
			result := runMode(t, writeProject(t, project.Files),
				[]string{"--only", "maint", "--json", "--all-findings", "--include-contextual"})
			var report struct {
				Maintainability struct {
					Findings []struct {
						maintFinding
						ContextualReason string
						Fix              struct {
							Changes []struct {
								File          string
								Line          int
								Before, After string
							}
						}
					}
				}
			}
			if err := json.Unmarshal([]byte(result.Stdout), &report); err != nil {
				t.Fatalf("%v: %s%s", err, result.Stdout, result.Stderr)
			}
			got := []string{}
			for _, finding := range report.Maintainability.Findings {
				reported := finding.maintFinding
				reported.Contextual = finding.ContextualReason != ""
				reported.Changes = [][]any{}
				for _, change := range finding.Fix.Changes {
					reported.Changes = append(reported.Changes, []any{change.File, change.Line, change.Before, change.After})
				}
				got = append(got, encodedFinding(t, reported))
			}
			want := []string{}
			for _, finding := range project.Findings {
				want = append(want, encodedFinding(t, finding))
			}
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("findings = %v\nwant %v", got, want)
			}
		})
	}
}

func encodedFinding(t *testing.T, finding maintFinding) string {
	t.Helper()
	encoded, err := json.Marshal(finding)
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}
