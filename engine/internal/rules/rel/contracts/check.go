// Breaking changes between the base and the working tree of the API contracts.
package contracts

import (
	"errors"
	"io/fs"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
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

var graphqlName = jsre.MustCompile(`\.(graphql|gql)$`, "")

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
	cache        readCache
	// unanswered is the first failure of a git that did not run to its end, which says nothing about the file it was
	// asked for.
	unanswered error
}

// Check compares the working tree of directory with the merge base of ref and HEAD. includes is false for the
// files the project's settings ignore. An error means the git state could not be read, in the words `rel
// contracts` prints.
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
			return nil, errors.New("Cannot list the files Git tracks under " + directory)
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
	worktree := fileSet(projectFiles)
	compared, err := run.compareOpenAPI(projectFiles, worktree)
	if err != nil {
		return nil, err
	}
	var sources, controllers []string
	if hasSuffix(documents, ".ts") {
		sources, controllers = run.typescriptSources(projectFiles)
	}
	forbidsUnknownInput := len(controllers) > 0 && run.projectForbidsUnknownInput(sources)
	typescript := &formatRun{run: run, files: run.filesOfFormat(".ts", selected, projectFiles), compared: map[string]bool{}}
	if len(typescript.files) > 0 && !run.mightUseTrpc() {
		typescript.files = nil
	}
	protobuf := &formatRun{run: run, files: run.filesOfFormat(".proto", selected, projectFiles), compared: typescript.compared}
	var trpcFindings, protobufFindings []*rule.Finding
	if len(typescript.files) > 0 || len(protobuf.files) > 0 {
		baseline, err := run.baselineFiles()
		if err != nil {
			return nil, err
		}
		for _, format := range []*formatRun{typescript, protobuf} {
			format.baseline, format.worktree, format.read = baseline, worktree, run.cachedSide
		}
		if len(typescript.files) > 0 {
			trpcFindings = typescript.trpcFindings()
		}
		if len(protobuf.files) > 0 {
			protobufFindings = protobuf.protobufFindings()
		}
		run.report.Incomplete = run.report.Incomplete || typescript.incomplete || protobuf.incomplete
	}
	for _, file := range documents {
		if graphqlName.Test(path.Base(file)) {
			run.report.Findings = append(run.report.Findings, run.comparison(file, compareGraphql)...)
		}
	}
	compared += run.compareRemovedContracts(projectFiles, worktree)
	run.report.Findings = append(run.report.Findings, run.controllerFindings(controllers, forbidsUnknownInput)...)
	run.report.Findings = slices.Concat(run.report.Findings, trpcFindings, protobufFindings)
	for _, file := range slices.Concat(documents, controllers) {
		delete(typescript.compared, file)
	}
	if run.unanswered != nil {
		run.skip("The API contracts were not fully compared: " + run.unanswered.Error())
	}
	run.report.ScannedFiles = len(documents) + compared + len(controllers) + len(typescript.compared)
	return run.report, nil
}

func hasSuffix(files []string, suffix string) bool {
	return slices.ContainsFunc(files, func(file string) bool { return strings.HasSuffix(file, suffix) })
}

func fileSet(files []string) map[string]bool {
	set := make(map[string]bool, len(files))
	for _, file := range files {
		set[file] = true
	}
	return set
}

// filesOfFormat are the project's and the deleted files of a format, when a changed one has it.
func (run *comparisonRun) filesOfFormat(extension string, selected []string, projectFiles []string) []string {
	if !hasSuffix(selected, extension) {
		return nil
	}
	var files []string
	seen := map[string]bool{}
	for _, group := range [][]string{projectFiles, run.deletedOrder} {
		for _, file := range group {
			if !strings.HasSuffix(file, extension) || seen[file] {
				continue
			}
			seen[file] = true
			if run.inScope(file) {
				files = append(files, file)
			}
		}
	}
	return files
}

func (run *comparisonRun) baselineFiles() (map[string]bool, error) {
	output, err := run.gitOutput(run.directory, "ls-tree", "-r", "--name-only", "-z", run.base, "--", ".")
	if err != nil {
		return nil, err
	}
	return fileSet(splitNul(output)), nil
}

// typescriptSources are the project's TypeScript files that exist, and the controllers among them.
func (run *comparisonRun) typescriptSources(projectFiles []string) (sources []string, controllers []string) {
	for _, file := range projectFiles {
		if !strings.HasSuffix(file, ".ts") || !run.inScope(file) {
			continue
		}
		if _, err := observed.Stat(filepath.Join(run.directory, filepath.FromSlash(file))); err != nil {
			continue
		}
		sources = append(sources, file)
		if strings.HasSuffix(file, ".controller.ts") {
			controllers = append(controllers, file)
		}
	}
	return sources, controllers
}

func (run *comparisonRun) git(directory string, args ...string) (string, bool) {
	result := run.query(directory, args, nil)
	return result.Stdout, result.OK
}

// query runs git, with input as its standard input when it is given, and remembers a run without an answer.
func (run *comparisonRun) query(directory string, args []string, input *string) system.GitResult {
	limit := gitOutputLimit
	result := system.RunGit(directory, args, system.GitRunOptions{UseCwd: true, MaxBuffer: &limit, Input: input})
	if run.unanswered == nil {
		run.unanswered = unanswered(result)
	}
	return result
}

// unanswered is the failure of a git that did not run to its end. Asked to be quiet, git ends with 1 for no. A file
// over the output limit is left out by name, and a missing git is reported by the first query.
func unanswered(result system.GitResult) error {
	if result.NotFound || errors.Is(result.Error, system.ErrGitOutputLimit) {
		return nil
	}
	if silent := result.SilentFailure(); silent != "" && *result.Status != 1 {
		return errors.New(silent)
	}
	return result.Error
}

// gitOutput is gitOutputOrThrow of lib/shared/system/git.ts.
func (run *comparisonRun) gitOutput(directory string, args ...string) (string, error) {
	result := run.query(directory, args, nil)
	switch {
	case result.Error != nil:
		return "", result.Error
	case !result.OK:
		return "", errors.New("Command failed: git " + strings.Join(args, " ") + "\n" + result.Stderr)
	}
	return result.Stdout, nil
}

func (run *comparisonRun) mergeBaseSince() (string, error) {
	if run.ref == "" || strings.HasPrefix(run.ref, "-") {
		return "", errors.New(`--changed-since needs a git ref such as origin/main; refs starting with "-" are rejected.`)
	}
	top, err := system.RepositoryTop(run.directory, gitOutputLimit)
	if err != nil {
		return "", err
	}
	resolved, ok := run.git(top, "rev-parse", "--verify", "--quiet", "--end-of-options", run.ref+"^{commit}")
	var base string
	if ok {
		base, ok = run.git(top, "merge-base", "--end-of-options", strings.TrimSpace(resolved), "HEAD")
	}
	if run.unanswered != nil {
		return "", run.unanswered
	}
	if !ok {
		return "", errors.New("Cannot resolve git ref `" + run.ref + "` or its merge base with HEAD. In a shallow CI clone, fetch full history " +
			"(`git fetch --unshallow`, or `fetch-depth: 0` in actions/checkout) and the branch you compare against.")
	}
	return strings.TrimSpace(base), nil
}

func (run *comparisonRun) readChanges() error {
	base, err := run.mergeBaseSince()
	if err != nil {
		return err
	}
	run.base = base
	diff, err := run.gitOutput(run.directory, "diff", "--name-status", "-z", "--no-renames", "--relative", "--end-of-options", run.base, "--", ".")
	if err != nil {
		return err
	}
	untracked, err := run.gitOutput(run.directory, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return err
	}
	run.recordChanges(diff, untracked)
	return nil
}

func (run *comparisonRun) recordChanges(diff, untracked string) {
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
		delete(run.deleted, file)
	}
	// Files removed from the index can still exist on disk. Compact in one pass after all matches.
	if len(run.deleted) != len(run.deletedOrder) {
		run.deletedOrder = slices.DeleteFunc(run.deletedOrder, func(file string) bool { return !run.deleted[file] })
	}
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

func (run *comparisonRun) readAtBase(file string) (string, bool) {
	return run.git(run.directory, "show", run.base+":./"+file)
}

// readProjectFile reads a file of the working tree.
func (run *comparisonRun) readProjectFile(file string) (string, bool) {
	if excludedContractPath(file) {
		return "", false
	}
	absolute, err := observed.Realpath(filepath.Join(run.directory, filepath.FromSlash(file)))
	if err != nil {
		return "", false
	}
	root, err := observed.Realpath(run.directory)
	if err != nil {
		return "", false
	}
	relative, err := filepath.Rel(filepath.FromSlash(root), filepath.FromSlash(absolute))
	if err != nil || relative == "." || excludedContractPath(filepath.ToSlash(relative)) {
		return "", false
	}
	info, err := observed.Stat(absolute)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	content, err := observed.ReadFile(absolute)
	if err != nil {
		return "", false
	}
	return system.DecodeUTF8(content), true
}

// readSide reads a file of the base commit ("old") or of the working tree.
func (run *comparisonRun) readSide(side string, file string) (string, bool) {
	if excludedContractPath(file) {
		return "", false
	}
	if side == "old" {
		return run.readAtBase(file)
	}
	return run.readProjectFile(file)
}

func (run *comparisonRun) skip(message string) {
	run.report.Incomplete = true
	run.report.Stderr = append(run.report.Stderr, system.TerminalSafe(message))
}

// comparison is one file of the base against the working tree.
func (run *comparisonRun) comparison(file string, compare func(oldText, newText string) ([]*rule.Finding, error)) []*rule.Finding {
	oldText, existed := run.readAtBase(file)
	if !existed {
		return nil
	}
	newText, readable := run.readProjectFile(file)
	if !readable {
		run.skip("Skipped " + file + ": Working tree source is unavailable.")
		return nil
	}
	var findings []*rule.Finding
	var failure error
	if err := contractPanic(func() { findings, failure = compare(oldText, newText) }); err != nil {
		failure = err
	}
	if failure != nil {
		var operationDoc operationDocumentError
		if !errors.As(failure, &operationDoc) {
			run.skip("Skipped " + file + ": " + failure.Error())
		}
		return nil
	}
	for _, finding := range findings {
		finding.Set("file", file)
	}
	return findings
}

// symlinkError is OpenApiSymlinkError.
type symlinkError struct{ file string }

func (e symlinkError) Error() string { return "symbolic links are unsupported: " + e.file }

// readOpenAPIAtBase is readOpenApiAtBase: found is false when the file did not exist at the base.
func (run *comparisonRun) readOpenAPIAtBase(file string) (text string, found bool, err error) {
	entry, ok := run.git(run.directory, "--literal-pathspecs", "ls-tree", "-z", run.base, "--", file)
	switch {
	case !ok:
		return "", false, errors.New("Cannot list OpenAPI document at the base: " + file)
	case entry == "":
		return "", false, nil
	case strings.HasPrefix(entry, "120000 "):
		return "", false, symlinkError{file: file}
	case !strings.HasPrefix(entry, "100644 blob ") && !strings.HasPrefix(entry, "100755 blob "):
		return "", false, errors.New("OpenAPI document is not a regular file at the base: " + file)
	}
	if text, ok = run.readAtBase(file); !ok {
		return "", false, errors.New("could not read OpenAPI document at the base: " + file)
	}
	return text, true, nil
}

// nodeFileError words a failed file system call as Node does.
func nodeFileError(err error, syscallName string, filename string) error {
	code, description := system.ErrorCode(err), ""
	switch code {
	case "ENOENT":
		description = "no such file or directory"
	case "EACCES":
		description = "permission denied"
	case "EPERM":
		description = "operation not permitted"
	case "EBUSY":
		description = "resource busy or locked"
	default:
		return err
	}
	return errors.New(code + ": " + description + ", " + syscallName + " '" + filename + "'")
}

func sameNativePath(left string, right string) bool {
	left, right = filepath.Clean(left), filepath.Clean(right)
	return left == right || (runtime.GOOS == "windows" && strings.EqualFold(left, right))
}

// readProjectDocument returns found false for a document that is null.
func readProjectDocument(root string, file string) (text string, found bool, err error) {
	requested := filepath.Join(root, filepath.FromSlash(file))
	entry, err := observed.Lstat(requested)
	if err != nil {
		return "", false, nodeFileError(err, "lstat", requested)
	}
	if entry.Mode()&fs.ModeSymlink != 0 {
		return "", false, symlinkError{file: file}
	}
	actual, err := observed.Realpath(requested)
	if err != nil {
		return "", false, nodeFileError(err, "realpath", requested)
	}
	if !sameNativePath(actual, requested) {
		return "", false, symlinkError{file: file}
	}
	if !entry.Mode().IsRegular() {
		return "", false, nil
	}
	content, err := observed.ReadFile(actual)
	if err != nil {
		return "", false, nodeFileError(err, "open", requested)
	}
	return system.DecodeUTF8(content), true, nil
}

func (run *comparisonRun) compareOpenAPI(projectFiles []string, listed map[string]bool) (compared int, err error) {
	root, err := observed.Realpath(run.directory)
	if err != nil {
		return 0, rule.Unsupported("contract checks of a folder that cannot be resolved")
	}
	for _, file := range projectFiles {
		if !openAPINames[path.Base(file)] || !run.inScope(file) || run.deleted[file] {
			continue
		}
		var counted bool
		var failure error
		if err := contractPanic(func() { counted, failure = run.compareOpenAPIDocument(filepath.FromSlash(root), file, listed) }); err != nil {
			failure = err
		}
		if failure != nil {
			// A broken entry could reference a changed file. Without a readable entry that cannot be ruled out.
			run.skip("Skipped " + file + ": incomplete OpenAPI comparison: " + failure.Error())
		}
		if counted {
			compared++
		}
	}
	return compared, nil
}

// compareOpenAPIDocument reports whether the document counts as compared.
func (run *comparisonRun) compareOpenAPIDocument(root string, file string, listed map[string]bool) (bool, error) {
	oldText, existed, err := run.readOpenAPIAtBase(file)
	if err != nil || !existed {
		return false, err
	}
	newText, found, err := readProjectDocument(root, file)
	if err != nil {
		return false, err
	}
	if !found {
		return false, errors.New("document is outside the project or is not a regular file")
	}
	compared, err := run.openAPIChanges(root, listed, openAPIDocument{file, oldText}, openAPIDocument{file, newText})
	if err != nil {
		return false, err
	}
	if !compared.affected && !compared.coverageUnknown {
		return false, nil
	}
	run.reportOpenAPI(file, compared)
	return true, nil
}

type openAPIDocument struct{ file, text string }

type openAPIComparison struct {
	findings []*rule.Finding
	// affected says a compared file changed; coverageUnknown, that one may have.
	affected, coverageUnknown bool
	unresolved                []string
}

func (run *comparisonRun) reportOpenAPI(file string, compared openAPIComparison) {
	if len(compared.unresolved) > 0 {
		run.skip("Skipped " + file + ": incomplete OpenAPI comparison: cannot resolve " + strings.Join(compared.unresolved, "; "))
		return
	}
	run.report.Findings = append(run.report.Findings, compared.findings...)
}

// openAPIChanges compares a document of the base with one of the working tree, which has another name after a rename.
func (run *comparisonRun) openAPIChanges(root string, listed map[string]bool, oldDocument, newDocument openAPIDocument) (openAPIComparison, error) {
	affected := run.changed[oldDocument.file] || oldDocument.file != newDocument.file
	coverageUnknown := false
	unresolved := jskit.NewSet[string]()
	options := &referenceOptions{entryFile: oldDocument.file, newEntryFile: newDocument.file}
	options.readDocument = func(side string, dependency string) (string, bool) {
		affected = affected || run.changed[dependency] || run.deleted[dependency]
		segments := strings.Split(dependency, "/")
		if slices.Contains(segments, "node_modules") || slices.Contains(segments, ".git") {
			return "", false
		}
		var text string
		var found bool
		var err error
		switch {
		case side == "old":
			text, found, err = run.readOpenAPIAtBase(dependency)
		case listed[dependency]:
			text, found, err = readProjectDocument(root, dependency)
		}
		var link symlinkError
		if errors.As(err, &link) {
			unresolved.Add(link.Error())
		}
		return text, found && err == nil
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
		unresolved.Add(location)
	}
	options.reportFindings = func() any { return affected && unresolved.Len() == 0 }
	findings, err := compareOpenApi(oldDocument.text, newDocument.text, options)
	return openAPIComparison{
		findings: findings, affected: affected, coverageUnknown: coverageUnknown, unresolved: unresolved.Values(),
	}, err
}
