package plan

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
)

// ContractScope is contractScope of cli.ts: which files, named from directory with forward slashes, are compared.
// caller is the working directory the selectors were typed in.
func ContractScope(caller, directory string, selectors []string, ignored func(file string) bool) (func(file string) bool, error) {
	if len(selectors) == 0 {
		return func(file string) bool { return !ignored(file) }, nil
	}
	folders, err := workspace.SelectedDirectoriesFrom(caller, directory, selectors)
	if err != nil {
		return nil, err
	}
	return func(file string) bool {
		inSelected := slices.ContainsFunc(folders, func(folder string) bool {
			return folder == "" || folder == "." || strings.HasPrefix(file, folder+"/")
		})
		return inSelected && !ignored(file)
	}, nil
}
