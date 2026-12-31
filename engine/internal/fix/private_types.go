package fix

// The verified-private-types recipe: makes locally used type declarations private once the application's own type and
// declaration check passes with the edits, which runs in memory.

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
	"github.com/loadwise-dev/loadwise/engine/internal/syntaxops"
)

const (
	privateTypesRecipe = "verified-private-types"
	// One baseline plus at most this many batch trials. An unrecognised diagnostic withholds the batch.
	maxPrivateTypeTrials = 3
	privateTypeNote      = "This batch passed the application’s TypeScript and declaration checks in memory. Confirm external users do not import the type before removing its export."
)

var exportedType = regexp.MustCompile(`^(\s*)export ((?:type|interface) ([$\w]+))`)

type privateTypeCandidate struct {
	finding    *jsv.Object
	file, name string
	change     edit.Change
}

// applicationConfig is the config that type-checks a private application nobody imports from: not a workspace, not a
// published package. "" means the project cannot be verified.
func applicationConfig(directory string) string {
	for _, name := range []string{"pnpm-workspace.yaml", "pnpm-workspace.yml", "lerna.json"} {
		if exists(filepath.Join(directory, name)) {
			return ""
		}
	}
	parsed, err := system.ParseJsonFile(observed.FS(), filepath.ToSlash(filepath.Join(directory, "package.json")))
	manifest, _ := parsed.(map[string]any)
	if err != nil || manifest["private"] != true {
		return ""
	}
	for _, field := range []string{"workspaces", "main", "module", "browser", "bin", "exports", "types", "typings", "typesVersions"} {
		if _, found := manifest[field]; found {
			return ""
		}
	}
	for _, name := range []string{"tsconfig.typecheck.json", "tsconfig.json"} {
		if config := filepath.Join(directory, name); exists(config) {
			return config
		}
	}
	return ""
}

// privateTypes is one use of the recipe.
type privateTypes struct {
	directory, config, run string
	// roots are the file keys of the application's sources, sources the lines of those read.
	roots   map[string]bool
	sources map[string][]string
}

func (p *privateTypes) candidate(finding *jsv.Object) (*privateTypeCandidate, error) {
	name, hasFile := finding.String("file")
	line, hasLine := finding.Int("line")
	if !hasFile || !hasLine {
		return nil, nil
	}
	file := fixwrite.Resolve(p.directory, name)
	realDirectory, directoryErr := observed.Realpath(p.directory)
	realFile, fileErr := observed.Realpath(file)
	if directoryErr != nil || fileErr != nil || system.FileKey(realFile) == system.FileKey(realDirectory) ||
		!system.IsPathInsideOrEqual(realDirectory, realFile) || !p.roots[system.FileKey(file)] {
		return nil, nil
	}
	if _, read := p.sources[file]; !read {
		text, err := fixwrite.ReadText(file)
		if err != nil {
			return nil, err
		}
		p.sources[file] = strings.Split(text, "\n")
	}
	if line < 1 || line > len(p.sources[file]) {
		return nil, nil
	}
	before := strings.TrimSuffix(p.sources[file][line-1], "\r")
	declaration := exportedType.FindStringSubmatch(before)
	if declaration == nil || declaration[3] != finding.Str("exportName") {
		return nil, nil
	}
	after := declaration[1] + declaration[2] + before[len(declaration[0]):]
	return &privateTypeCandidate{finding, file, declaration[3], edit.Change{File: name, Line: line, Before: before, After: after}}, nil
}

// errorsWith are the errors of the application's check with the candidates' edits. It also checks the declarations the
// application would emit, where a private type an exported signature still names is an error.
func (p *privateTypes) errorsWith(candidates []*privateTypeCandidate) ([]string, error) {
	edited := map[string][]string{}
	for _, candidate := range candidates {
		if edited[candidate.file] == nil {
			edited[candidate.file] = slices.Clone(p.sources[candidate.file])
		}
		row := &edited[candidate.file][candidate.change.Line-1]
		*row = candidate.change.After + strings.TrimPrefix(*row, candidate.change.Before)
	}
	overrides := map[string]string{}
	for file, lines := range edited {
		overrides[file] = strings.Join(lines, "\n")
	}
	report, err := syntaxops.ProjectErrors(p.config, overrides, p.run)
	return report.Errors, err
}

// attachPrivateTypes gives the findings that suggest the recipe a fix, once the check passes with all of them.
func (session *Session) attachPrivateTypes(findings []*jsv.Object, directory string) ([]*jsv.Object, error) {
	var proposed []*jsv.Object
	for _, finding := range findings {
		if finding.Str("suggestedRecipe") == privateTypesRecipe && finding.Object("fix") == nil && finding.Str("contextualReason") == "" {
			proposed = append(proposed, finding)
		}
	}
	if len(proposed) == 0 {
		return findings, nil
	}
	p := &privateTypes{directory: directory, config: applicationConfig(directory), run: newTypeRun(), roots: map[string]bool{}, sources: map[string][]string{}}
	var baseline syntaxops.ProjectReport
	if p.config != "" {
		var err error
		if baseline, err = syntaxops.ProjectErrors(p.config, nil, p.run); err != nil {
			return nil, err
		}
	}
	if baseline.Roots == nil {
		session.warn("Private type verification requires a private single application with a readable TypeScript configuration.")
		return findings, nil
	}
	for _, root := range baseline.Roots {
		p.roots[system.FileKey(filepath.FromSlash(root))] = true
	}
	var candidates []*privateTypeCandidate
	for _, finding := range proposed {
		candidate, err := p.candidate(finding)
		if err != nil {
			return nil, err
		}
		if candidate != nil {
			candidates = append(candidates, candidate)
		}
	}
	if len(candidates) > 0 && len(baseline.Errors) > 0 {
		session.warn(fmt.Sprintf("Private type verification skipped: baseline TypeScript check returned TS%d. %s", baseline.FirstCode, baseline.Errors[0]))
		return findings, nil
	}
	return findings, p.attachPassing(candidates)
}

func (p *privateTypes) attachPassing(candidates []*privateTypeCandidate) error {
	for trial := 0; trial < maxPrivateTypeTrials && len(candidates) > 0; trial++ {
		messages, err := p.errorsWith(candidates)
		if err != nil {
			return err
		}
		if len(messages) == 0 {
			for _, candidate := range candidates {
				candidate.finding.Set("fix", jsv.NewObject(jsv.Member{Key: "requiresReview", Value: true}, jsv.Member{Key: "safety", Value: "unsafe"},
					jsv.Member{Key: "changes", Value: []any{candidate.change.Object()}}, jsv.Member{Key: "note", Value: privateTypeNote}))
				candidate.finding.Set("fixable", true)
			}
			return nil
		}
		remaining := slices.DeleteFunc(slices.Clone(candidates), func(candidate *privateTypeCandidate) bool {
			return slices.ContainsFunc(messages, func(message string) bool { return strings.Contains(message, "'"+candidate.name+"'") })
		})
		if len(remaining) == len(candidates) {
			return nil
		}
		candidates = remaining
	}
	return nil
}
