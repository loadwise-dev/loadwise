// OpenAPI and GraphQL files that are gone from the working tree.
package contracts

import (
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
)

var (
	openAPIExtension = jsre.MustCompile(`\.(?:json|ya?ml)$`, "i")
	openAPIMarker    = jsre.MustCompile(`\b(?:openapi|swagger)\b`, "")
)

// removedContracts compares deleted contract files with what the working tree offers instead: a renamed file still
// serves its contract, and so does a definition that moved to another schema file.
type removedContracts struct {
	run          *comparisonRun
	root         string
	projectFiles []string
	listed       map[string]bool
	// added are the files of the working tree that the base does not have.
	added []string
	// openAPIDocuments are the added documents and those already there; read at the first deleted document.
	openAPIAdded, openAPIKept []openAPIDocument
	openAPIRead               bool
}

// compareRemovedContracts reports the deleted OpenAPI and GraphQL files and returns how many it compared.
func (run *comparisonRun) compareRemovedContracts(projectFiles []string, listed map[string]bool) int {
	var documents, schemas []string
	for _, file := range run.deletedOrder {
		isDocument, isSchema := openAPINames[path.Base(file)], graphqlName.Test(path.Base(file))
		// A fixture serves no client, and a file Git now ignores is generated instead of committed.
		if !isDocument && !isSchema || !run.inScope(file) || sharedmisc.TestPathKindOf(file) != sharedmisc.TestPathNone || run.isIgnored(file) {
			continue
		}
		if isDocument {
			documents = append(documents, file)
		} else {
			schemas = append(schemas, file)
		}
	}
	if len(documents)+len(schemas) == 0 {
		return 0
	}
	root, err := observed.Realpath(run.directory)
	if err != nil {
		run.skip("Skipped the deleted API contracts: " + err.Error())
		return 0
	}
	baseline, err := run.baselineFiles()
	if err != nil {
		run.skip("Skipped the deleted API contracts: " + err.Error())
		return 0
	}
	removed := &removedContracts{run: run, root: filepath.FromSlash(root), projectFiles: projectFiles, listed: listed}
	removed.added = slices.DeleteFunc(slices.Clone(run.changedOrder), func(file string) bool { return baseline[file] || !run.inScope(file) })
	compared := 0
	for _, file := range documents {
		compared += removed.guarded(file, removed.compareOpenAPI)
	}
	surviving := removed.survivingSchemas(len(schemas) > 0)
	for _, file := range schemas {
		compared += removed.guarded(file, func(file string) (bool, error) { return removed.compareGraphql(file, surviving) })
	}
	return compared
}

// guarded returns 1 when the file was compared.
func (removed *removedContracts) guarded(file string, compare func(file string) (bool, error)) int {
	var counted bool
	var failure error
	if err := contractPanic(func() { counted, failure = compare(file) }); err != nil {
		failure = err
	}
	if failure != nil {
		removed.run.skip("Skipped deleted " + file + ": " + failure.Error())
	}
	if counted {
		return 1
	}
	return 0
}

func (run *comparisonRun) isIgnored(file string) bool {
	// --no-index: the deletion may not be staged yet.
	_, ignored := run.git(run.directory, "check-ignore", "--quiet", "--no-index", "--", file)
	return ignored
}

func (removed *removedContracts) readOpenAPIDocuments() {
	if removed.openAPIRead {
		return
	}
	removed.openAPIRead = true
	for _, file := range removed.added {
		if !openAPIExtension.Test(file) {
			continue
		}
		if text, readable := removed.run.readProjectFile(file); readable && openAPIMarker.Test(text) {
			removed.openAPIAdded = append(removed.openAPIAdded, openAPIDocument{file, text})
		}
	}
	for _, file := range removed.projectFiles {
		if !openAPINames[path.Base(file)] {
			continue
		}
		if text, readable := removed.run.readProjectFile(file); readable {
			removed.openAPIKept = append(removed.openAPIKept, openAPIDocument{file, text})
		}
	}
}

func (removed *removedContracts) compareOpenAPI(file string) (bool, error) {
	text, found, err := removed.run.readOpenAPIAtBase(file)
	if err != nil || !found {
		return false, err
	}
	removed.readOpenAPIDocuments()
	same := func(document openAPIDocument) bool { return document.text == text }
	if slices.ContainsFunc(removed.openAPIAdded, same) || slices.ContainsFunc(removed.openAPIKept, same) {
		return true, nil
	}
	old := openAPIDocument{file, text}
	// The new name of a renamed document is the added one that keeps the most of it.
	closest, err := removed.run.openAPIChanges(removed.root, removed.listed, old, openAPIDocument{removedDocumentName(file), "{}"})
	if err != nil {
		return false, err
	}
	for _, document := range removed.openAPIAdded {
		candidate, err := removed.run.openAPIChanges(removed.root, removed.listed, old, document)
		if err == nil && len(candidate.unresolved) == 0 && len(candidate.findings) < len(closest.findings) {
			closest = candidate
		}
	}
	removed.run.reportOpenAPI(file, closest)
	return true, nil
}

// removedDocumentName names the empty document a deleted one is compared with; no finding points into it.
func removedDocumentName(file string) string {
	return path.Join(path.Dir(file), "removed-"+path.Base(file))
}

// survivingSchemas is every readable schema file of the working tree as one document.
func (removed *removedContracts) survivingSchemas(needed bool) string {
	var schemas strings.Builder
	if !needed {
		return ""
	}
	for _, file := range removed.projectFiles {
		if !graphqlName.Test(path.Base(file)) || !removed.run.inScope(file) {
			continue
		}
		text, readable := removed.run.readProjectFile(file)
		if !readable {
			continue
		}
		if _, err := parseSdl(text); err == nil {
			schemas.WriteString(text + "\n")
		}
	}
	return schemas.String()
}

func (removed *removedContracts) compareGraphql(file string, surviving string) (bool, error) {
	oldText, existed := removed.run.readAtBase(file)
	if !existed {
		return false, nil
	}
	// A client's operation document, or a schema that never parsed, is no contract that was served.
	oldDocument, err := parseSdl(oldText)
	if err != nil {
		return false, nil
	}
	findings, err := compareGraphql(oldText, surviving)
	if err != nil {
		return false, err
	}
	// What changed inside a definition is only known when the file it moved to is.
	report := func(findings []*rule.Finding, side string, file string) {
		for _, finding := range findings {
			if finding.String("side") == side {
				finding.Set("file", file)
				removed.run.report.Findings = append(removed.run.report.Findings, finding)
			}
		}
	}
	report(findings, "old", file)
	if renamed, text := removed.renamedSchema(oldDocument); renamed != "" {
		if changes, err := compareGraphql(oldText, text); err == nil {
			report(changes, "new", renamed)
		}
	}
	return true, nil
}

// renamedSchema is the added schema file that defines at least half of the types of a deleted one.
func (removed *removedContracts) renamedSchema(oldDocument *sdlDocument) (renamed string, text string) {
	most := (oldDocument.types.Len() - 1) / 2
	for _, file := range removed.added {
		if !graphqlName.Test(path.Base(file)) {
			continue
		}
		candidate, readable := removed.run.readProjectFile(file)
		if !readable {
			continue
		}
		document, err := parseSdl(candidate)
		if err != nil {
			continue
		}
		kept := 0
		oldDocument.types.Each(func(name string, _ *typeDefinition) {
			if document.types.Has(name) {
				kept++
			}
		})
		if kept > most {
			most, renamed, text = kept, file, candidate
		}
	}
	return renamed, text
}
