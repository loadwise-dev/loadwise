package fix

// `--recipe <file.cjs>`, a user's own replacements for manual findings. What a recipe returns is checked here and
// becomes a fix that needs review.

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/fix/edit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

//go:embed recipe_helper.cjs
var recipeHelper string

const maxSafeInteger = 1<<53 - 1

type recipeRequest struct {
	Operation string          `json:"operation"`
	File      string          `json:"file,omitempty"`
	Key       string          `json:"key,omitempty"`
	Finding   json.RawMessage `json:"finding,omitempty"`
	Source    string          `json:"source"`
}

type recipeSource struct {
	source string
	lines  []string
}

func readRecipeSource(file, directory, root string) (recipeSource, error) {
	target, err := observed.Realpath(fixwrite.Resolve(directory, file))
	if err != nil {
		return recipeSource{}, err
	}
	if system.FileKey(target) == system.FileKey(root) || !system.IsPathInsideOrEqual(root, target) {
		return recipeSource{}, errors.New("Recipe target is outside the current project: " + file)
	}
	if info, err := observed.Stat(target); err != nil {
		return recipeSource{}, err
	} else if !info.Mode().IsRegular() {
		return recipeSource{}, errors.New("Recipe target must be a source file: " + file)
	}
	text, err := fixwrite.ReadText(target)
	if err != nil {
		return recipeSource{}, err
	}
	source := strings.TrimPrefix(text, fixwrite.ByteOrderMark)
	return recipeSource{source, strings.Split(strings.ReplaceAll(source, "\r\n", "\n"), "\n")}, nil
}

func recipeChange(replacement jsv.Value, lines []string, file string) (edit.Change, error) {
	object, _ := replacement.(*jsv.Object)
	if object == nil || slices.ContainsFunc(object.Keys(), func(key string) bool { return !slices.Contains([]string{"line", "before", "after"}, key) }) {
		return edit.Change{}, errors.New("Each replacement accepts only line, before and after.")
	}
	line, hasLine := object.Number("line")
	before, hasBefore := object.String("before")
	after, hasAfter := object.String("after")
	if !hasLine || line != float64(int64(line)) || line < 1 || line > maxSafeInteger || !hasBefore || before == "" || !hasAfter {
		return edit.Change{}, errors.New("Each replacement needs a positive line, nonempty before text and string after text.")
	}
	original, updated := strings.ReplaceAll(before, "\r\n", "\n"), strings.ReplaceAll(after, "\r\n", "\n")
	rows, first := strings.Split(original, "\n"), int(line)-1
	if original == updated || first+len(rows) > len(lines) || !slices.Equal(lines[first:first+len(rows)], rows) {
		return edit.Change{}, fmt.Errorf("Expected an edit matching complete source lines at %s:%s.", file, jskit.NumberToString(line))
	}
	return edit.Change{File: file, Line: int(line), Before: original, After: updated}, nil
}

func recipeChanges(answer json.RawMessage, lines []string, file string) ([]any, error) {
	parsed, err := jsv.Parse(string(answer))
	if err != nil {
		return nil, err
	}
	replacements, isList := parsed.([]any)
	if !isList || len(replacements) == 0 {
		return nil, errors.New("Return a nonempty array of replacements or null to leave the finding manual.")
	}
	changes := make([]any, len(replacements))
	for index, replacement := range replacements {
		change, err := recipeChange(replacement, lines, file)
		if err != nil {
			return nil, err
		}
		changes[index] = change.Object()
	}
	return changes, nil
}

// attachRecipe gives manual findings the replacements of the recipes in filename.
func (session *Session) attachRecipe(findings []*jsv.Object, filename, directory string) ([]*jsv.Object, error) {
	file := fixwrite.Resolve(session.Cwd, filename)
	info, err := observed.Stat(file)
	if filepath.Ext(file) == ".cjs" && errors.Is(err, fs.ErrNotExist) {
		return nil, usage("ENOENT: no such file or directory, stat '" + file + "'")
	}
	if filepath.Ext(file) == ".cjs" && err != nil {
		return nil, errors.New(system.ErrorMessage(err))
	}
	if filepath.Ext(file) != ".cjs" || !info.Mode().IsRegular() {
		return nil, errors.New("A fix recipe must be an explicitly named .cjs file.")
	}
	helper := &nodeHelper{node: session.Node, script: recipeHelper, name: "The fix recipe", stderr: session.Stderr}
	defer helper.close()
	explained := func(err error) error {
		if errors.Is(err, errHelperStopped) {
			return helper.failure
		}
		return errors.New(system.ErrorMessage(err))
	}
	keys, err := ask[[]string](helper, recipeRequest{Operation: "load", File: file})
	if err != nil {
		return nil, explained(err)
	}
	root, err := observed.Realpath(directory)
	if err != nil {
		return nil, err
	}
	sources := map[string]recipeSource{}
	result := make([]*jsv.Object, len(findings))
	for index, finding := range findings {
		result[index] = finding
		key, name := finding.Str("checker")+"/"+finding.Str("ruleId"), finding.Str("file")
		if finding.Object("fix") != nil || !slices.Contains(keys, key) || name == "" {
			continue
		}
		changes, err := func() ([]any, error) {
			source, loaded := sources[name]
			if !loaded {
				var err error
				if source, err = readRecipeSource(name, directory, root); err != nil {
					return nil, err
				}
				sources[name] = source
			}
			answer, err := ask[json.RawMessage](helper, recipeRequest{Operation: "run", Key: key,
				Finding: json.RawMessage(jsv.MustStringify(finding, 0)), Source: source.source})
			if err != nil || len(answer) == 0 || string(answer) == "null" {
				return nil, err
			}
			return recipeChanges(answer, source.lines, name)
		}()
		if err != nil {
			return nil, fmt.Errorf("Fix recipe %s (#%s): %w", key, finding.Str("id"), explained(err))
		}
		if changes != nil {
			result[index] = finding.Clone()
			result[index].Set("fixable", true)
			result[index].Set("fix", jsv.NewObject(jsv.Member{Key: "requiresReview", Value: true}, jsv.Member{Key: "safety", Value: "unsafe"}, jsv.Member{Key: "changes", Value: changes}))
		}
	}
	return result, nil
}
