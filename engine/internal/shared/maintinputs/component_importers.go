package maintinputs

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// isComponent reports whether the file is a component listed as a container: it imports modules and is never a target.
func (project *projectResolver) isComponent(filename string) bool {
	return sharedmisc.IsImporterFile(filename) && project.containers[project.key(filename)]
}

// resolveFromReferences tries the projects a solution config references: their file lists name no components, so the
// aliases a component uses are known only there.
func (project *projectResolver) resolveFromReferences(specifier, filename string, usage *ast.Node) (string, bool) {
	for _, reference := range project.references {
		settings := *reference
		settings.formats = map[string]ast.SourceFileMetaData{}
		if resolved, ok := project.resolveWith(&settings, specifier, tspath.NormalizePath(filename), usage, nil); ok {
			return resolved, true
		}
	}
	return "", false
}
