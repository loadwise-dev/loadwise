// Port of checkContracts of lib/performance/contracts/cli.ts and of its git-files.ts, for the comparisons this engine
// makes: OpenAPI JSON and GraphQL SDL. Projects with NestJS controllers, tRPC routers, changed Protobuf files or YAML
// OpenAPI documents still need the Node CLI, so Check reports them as unsupported rather than comparing a part.
package contracts

import (
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// Report is the ContractsResult before ids, settings and report-relative paths, which the finish applies.
type Report struct {
	ScannedFiles int
	// Findings name their file relative to the compared folder with forward slashes.
	Findings   []*rule.Finding
	Incomplete bool
	// Stderr are the lines about files that could not be compared.
	Stderr []string
}

var openAPINames = map[string]bool{
	"openapi.json": true, "swagger.json": true, "openapi.yaml": true,
	"openapi.yml": true, "swagger.yaml": true, "swagger.yml": true,
}

var (
	graphqlName = jsre.MustCompile(`\.(graphql|gql)$`, "")
	// A module name written with escapes could still spell @trpc/server.
	escapedModuleName = jsre.MustCompile(`(?:from|import|require)\s*\(?\s*['"][^'"\n]*\\`, "")
)

const gitOutputLimit = 64 * 1024 * 1024

type comparisonRun struct {
	directory string
	base      string
	ref       string
	changed   map[string]bool
	deleted   map[string]bool
	// changedOrder keeps the order git lists the paths in, which the report follows.
	changedOrder []string
	deletedOrder []string
	includes     func(string) bool
	report       *Report
}

// Check compares the working tree of directory with the merge base of ref and HEAD. includes is false for the
// files the project's settings ignore. An unsupported error means only the Node CLI can answer.
func Check(directory string, ref string, includes func(file string) bool) (*Report, error) {
	defer scanservice.EnableGit()()
	run := &comparisonRun{directory: directory, ref: ref, includes: includes, report: &Report{}}
	if err := run.readChanges(); err != nil {
		return nil, err
	}
	var projectFiles []string
	if len(run.changedOrder) > 0 || len(run.deletedOrder) > 0 {
		files, listed := system.ListNonLinkFiles(directory)
		if !listed {
			return nil, rule.Unsupported("contract checks that cannot list the project files")
		}
		projectFiles = files
	}
	var documents, selected []string
	for _, file := range run.changedOrder {
		if run.inScope(file) && !openAPINames[path.Base(file)] {
			documents = append(documents, file)
		}
	}
	selected = append(selected, documents...)
	for _, file := range run.deletedOrder {
		if run.inScope(file) {
			selected = append(selected, file)
		}
	}
	if err := run.checkUnported(documents, selected, projectFiles); err != nil {
		return nil, err
	}
	compared, err := run.compareOpenAPI(projectFiles)
	if err != nil {
		return nil, err
	}
	for _, file := range documents {
		if graphqlName.Test(path.Base(file)) {
			run.compareSchema(file)
		}
	}
	run.report.ScannedFiles = len(documents) + compared
	return run.report, nil
}

func (run *comparisonRun) git(directory string, args ...string) (string, bool) {
	limit := gitOutputLimit
	result := system.RunGit(directory, args, system.GitRunOptions{UseCwd: true, MaxBuffer: &limit})
	return result.Stdout, result.OK
}

func (run *comparisonRun) readChanges() error {
	failed := rule.Unsupported("contract checks whose git changes cannot be read")
	if run.ref == "" || strings.HasPrefix(run.ref, "-") {
		return failed
	}
	top, ok := run.git(run.directory, "rev-parse", "--show-toplevel")
	if !ok {
		return failed
	}
	top = strings.TrimSpace(top)
	resolved, ok := run.git(top, "rev-parse", "--verify", "--quiet", "--end-of-options", run.ref+"^{commit}")
	if !ok {
		return failed
	}
	base, ok := run.git(top, "merge-base", "--end-of-options", strings.TrimSpace(resolved), "HEAD")
	if !ok {
		return failed
	}
	run.base = strings.TrimSpace(base)
	diff, ok := run.git(run.directory, "diff", "--name-status", "-z", "--no-renames", "--relative", "--end-of-options", run.base, "--", ".")
	if !ok {
		return failed
	}
	untracked, ok := run.git(run.directory, "ls-files", "--others", "--exclude-standard", "-z")
	if !ok {
		return failed
	}
	run.changed, run.deleted = map[string]bool{}, map[string]bool{}
	addChanged := func(file string) {
		if !run.changed[file] {
			run.changed[file] = true
			run.changedOrder = append(run.changedOrder, file)
		}
	}
	entries := splitNul(diff)
	for index := 0; index+1 < len(entries); index += 2 {
		if file := entries[index+1]; entries[index] != "D" {
			addChanged(file)
		} else if !run.deleted[file] {
			run.deleted[file] = true
			run.deletedOrder = append(run.deletedOrder, file)
		}
	}
	for _, file := range splitNul(untracked) {
		addChanged(file)
		if run.deleted[file] {
			delete(run.deleted, file)
			run.deletedOrder = slices.DeleteFunc(run.deletedOrder, func(deleted string) bool { return deleted == file })
		}
	}
	return nil
}

func splitNul(output string) []string {
	return slices.DeleteFunc(strings.Split(output, "\x00"), func(entry string) bool { return entry == "" })
}

func excludedContractPath(file string) bool {
	segments := strings.Split(strings.ToLower(file), "/")
	return filepath.IsAbs(file) || strings.HasPrefix(file, "/") || strings.Contains(file, `\`) ||
		slices.Contains(segments, "..") || slices.Contains(segments, ".git") || slices.Contains(segments, "node_modules")
}

func (run *comparisonRun) inScope(file string) bool {
	return !excludedContractPath(file) && run.includes(file)
}

// checkUnported stops before any comparison when the DTO, tRPC or Protobuf comparers would look at something.
func (run *comparisonRun) checkUnported(documents, selected, projectFiles []string) error {
	hasSuffix := func(files []string, suffix string) bool {
		return slices.ContainsFunc(files, func(file string) bool { return strings.HasSuffix(file, suffix) })
	}
	if hasSuffix(selected, ".proto") {
		return rule.Unsupported("the Protobuf contract checks")
	}
	if hasSuffix(documents, ".ts") {
		for _, file := range projectFiles {
			if !strings.HasSuffix(file, ".controller.ts") || !run.inScope(file) {
				continue
			}
			if _, err := os.Stat(filepath.Join(run.directory, filepath.FromSlash(file))); err == nil {
				return rule.Unsupported("the NestJS DTO contract checks")
			}
		}
	}
	if hasSuffix(selected, ".ts") && run.mightUseTrpc() {
		return rule.Unsupported("the tRPC contract checks")
	}
	return nil
}

// mightUseTrpc is false only where no baseline source can import initTRPC from @trpc/server.
func (run *comparisonRun) mightUseTrpc() bool {
	limit := gitOutputLimit
	result := system.RunGit(run.directory, []string{"grep", "-l", "-z", "-F", "-e", "@trpc/server", "-e", "initTRPC", "-e", `\u`,
		run.base, "--", "*.ts", ":(exclude,glob,icase)**/node_modules/**"}, system.GitRunOptions{UseCwd: true, MaxBuffer: &limit})
	if !result.OK {
		return result.Status == nil || *result.Status != 1 || result.Stderr != ""
	}
	for _, match := range splitNul(result.Stdout) {
		file, found := strings.CutPrefix(match, run.base+":")
		if !found || excludedContractPath(file) {
			return true
		}
		text, readable := run.readAtBase(file)
		if !readable || strings.Contains(text, "@trpc/server") || escapedModuleName.Test(text) {
			return true
		}
	}
	return false
}

func (run *comparisonRun) readAtBase(file string) (string, bool) {
	return run.git(run.directory, "show", run.base+":./"+file)
}

// readProjectFile is readProjectFile of cli.ts for the working tree.
func (run *comparisonRun) readProjectFile(file string) (string, bool) {
	if excludedContractPath(file) {
		return "", false
	}
	absolute, err := filepath.EvalSymlinks(filepath.Join(run.directory, filepath.FromSlash(file)))
	if err != nil {
		return "", false
	}
	root, err := filepath.EvalSymlinks(run.directory)
	if err != nil {
		return "", false
	}
	relative, err := filepath.Rel(root, absolute)
	if err != nil || relative == "." || excludedContractPath(filepath.ToSlash(relative)) {
		return "", false
	}
	content, err := os.ReadFile(absolute)
	if err != nil {
		return "", false
	}
	return strings.ToValidUTF8(string(content), "\uFFFD"), true
}

func (run *comparisonRun) skip(message string) {
	run.report.Incomplete = true
	run.report.Stderr = append(run.report.Stderr, system.TerminalSafe(message))
}

func (run *comparisonRun) compareSchema(file string) {
	oldText, existed := run.readAtBase(file)
	if !existed {
		return
	}
	newText, readable := run.readProjectFile(file)
	if !readable {
		run.skip("Skipped " + file + ": Working tree source is unavailable.")
		return
	}
	findings, err := compareGraphql(oldText, newText)
	if err != nil {
		if !isOperationDocumentMessage(err.Error()) {
			run.skip("Skipped " + file + ": " + err.Error())
		}
		return
	}
	for _, finding := range findings {
		run.report.Findings = append(run.report.Findings, finding.Set("file", file))
	}
}

// isOperationDocumentMessage recognises OperationDocumentError: client operation documents share the .graphql
// extension and are skipped quietly.
func isOperationDocumentMessage(message string) bool {
	return message == `Unexpected end of file after "extend"` || strings.HasSuffix(message, " is not a type-system definition")
}

// readOpenAPIAtBase is readOpenApiAtBase: found is false when the file did not exist at the base.
func (run *comparisonRun) readOpenAPIAtBase(file string) (text string, found bool, err error) {
	unreadable := rule.Unsupported("an OpenAPI document that cannot be read at the base: %s", file)
	entry, ok := run.git(run.directory, "--literal-pathspecs", "ls-tree", "-z", run.base, "--", file)
	switch {
	case !ok:
		return "", false, unreadable
	case entry == "":
		return "", false, nil
	case !strings.HasPrefix(entry, "100644 blob ") && !strings.HasPrefix(entry, "100755 blob "):
		return "", false, unreadable
	}
	text, ok = run.readAtBase(file)
	if !ok || strings.ContainsRune(text, utf8.RuneError) {
		return "", false, unreadable
	}
	return text, true, nil
}

// readProjectDocument is readProjectDocument of contract-reads.ts; a link is an error there.
func readProjectDocument(root string, file string) (string, error) {
	requested := filepath.Join(root, filepath.FromSlash(file))
	unreadable := rule.Unsupported("an OpenAPI document that is not a plain file of the project: %s", file)
	actual, err := filepath.EvalSymlinks(requested)
	if err != nil || !strings.EqualFold(actual, requested) {
		return "", unreadable
	}
	content, err := os.ReadFile(actual)
	if err != nil || !utf8.Valid(content) {
		return "", unreadable
	}
	return string(content), nil
}

func (run *comparisonRun) compareOpenAPI(projectFiles []string) (compared int, err error) {
	root, err := filepath.EvalSymlinks(run.directory)
	if err != nil {
		return 0, rule.Unsupported("contract checks of a folder that cannot be resolved")
	}
	listed := map[string]bool{}
	for _, file := range projectFiles {
		listed[file] = true
	}
	for _, file := range projectFiles {
		if !openAPINames[path.Base(file)] || !run.inScope(file) || run.deleted[file] {
			continue
		}
		counted, err := run.compareOpenAPIDocument(root, file, listed)
		if err != nil {
			return 0, err
		}
		if counted {
			compared++
		}
	}
	return compared, nil
}

// compareOpenAPIDocument reports whether the document counts as compared. Every failure to read or parse the entry is
// left to Node, whose message about it this port does not reproduce.
func (run *comparisonRun) compareOpenAPIDocument(root string, file string, listed map[string]bool) (bool, error) {
	oldText, existed, err := run.readOpenAPIAtBase(file)
	if err != nil || !existed {
		return false, err
	}
	newText, err := readProjectDocument(root, file)
	if err != nil {
		return false, err
	}
	affected := run.changed[file]
	coverageUnknown := false
	var unresolved []string
	var readFailure error
	options := &referenceOptions{entryFile: file}
	options.readDocument = func(side string, dependency string) (string, bool) {
		affected = affected || run.changed[dependency] || run.deleted[dependency]
		segments := strings.Split(dependency, "/")
		if slices.Contains(segments, "node_modules") || slices.Contains(segments, ".git") {
			return "", false
		}
		if side == "old" {
			text, found, err := run.readOpenAPIAtBase(dependency)
			readFailure = errors.Join(readFailure, err)
			return text, found
		}
		if !listed[dependency] {
			return "", false
		}
		text, err := readProjectDocument(root, dependency)
		readFailure = errors.Join(readFailure, err)
		return text, err == nil
	}
	options.onUnresolved = func(side, fromFile, reference, reason string, unknownCoverage bool) {
		coverageUnknown = coverageUnknown || unknownCoverage
		version := "working tree"
		if side == "old" {
			version = "comparison base"
		}
		location := fromFile + " refers to " + jsv.Quote(reference) + " in the " + version
		if reason != "" {
			location += " (" + reason + ")"
		}
		if !slices.Contains(unresolved, location) {
			unresolved = append(unresolved, location)
		}
	}
	options.reportFindings = func() any { return affected && len(unresolved) == 0 }
	findings, err := compareOpenApi(oldText, newText, options)
	if readFailure != nil {
		return false, readFailure
	}
	if err != nil {
		return false, rule.Unsupported("an OpenAPI comparison that fails: %v", err)
	}
	if !affected && !coverageUnknown {
		return false, nil
	}
	if len(unresolved) > 0 {
		run.skip("Skipped " + file + ": incomplete OpenAPI comparison: cannot resolve " + strings.Join(unresolved, "; "))
		return true, nil
	}
	run.report.Findings = append(run.report.Findings, findings...)
	return true, nil
}
