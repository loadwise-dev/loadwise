// Package secfiles holds the file-based security checks `loadwise sec` runs over the project folder next to the
// TypeScript analysis (env files, Dockerfiles, compose files, CI configuration, web server and hosting configuration,
// package scripts, Terraform, Jenkinsfiles, Kubernetes manifests and component markup).
package secfiles

import (
	"cmp"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/filesindex"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/filesinjection"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/filesnginx"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/filesci"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/filesreview"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const (
	maxFileBytes    = 1 << 20
	binarySniffSize = 8000
	testSourceText  = "Test or example source."
	lockFileName    = "actions.lock"
	workflowsFolder = ".github/workflows"
)

var (
	skippedExtensions = map[string]bool{}
	skippedNames      = map[string]bool{"npm-shrinkwrap.json": true, "package-lock.json": true, "pnpm-lock.yaml": true, "yarn.lock": true}
	skippedName       = jsre.MustCompile(`\.min\.`, "i")
	componentFile     = jsre.MustCompile(`\.(vue|svelte)$`, "i")
	yamlFile          = jsre.MustCompile(`\.ya?ml$`, "i")
)

func init() {
	for _, extension := range strings.Split(".png .jpg .jpeg .gif .webp .ico .pdf .zip .gz .tgz .woff .woff2 .ttf .eot .mp3 .mp4 .wasm .map .lock .svg", " ") {
		skippedExtensions[extension] = true
	}
}

var exampleLanguages = map[string]string{
	"azure-pipelines-script-injection":            "yaml",
	"bitbucket-pipelines-script-injection":        "yaml",
	"bitbucket-pipelines-unpinned-image":          "yaml",
	"circleci-script-injection":                   "yaml",
	"circleci-unpinned-image":                     "yaml",
	"circleci-unpinned-orb":                       "yaml",
	"committed-secret":                            "dotenv",
	"compose-hardcoded-secret":                    "yaml",
	"config-cors-credentials-any-origin":          "nginx",
	"config-unsafe-security-header":               "nginx",
	"github-actions-pull-request-target-checkout": "yaml",
	"github-actions-script-injection":             "yaml",
	"github-actions-unpinned-action":              "yaml",
	"gitlab-ci-script-injection":                  "yaml",
	"gitlab-ci-unpinned-image":                    "yaml",
	"gitlab-ci-unpinned-include":                  "yaml",
	"hosting-redirect-external-wildcard":          "json",
	"jenkinsfile-credential-interpolation":        "groovy",
	"jenkinsfile-script-injection":                "groovy",
	"kubernetes-privileged-container":             "yaml",
	"nginx-proxy-pass-request-host":               "nginx",
	"package-script-remote-code":                  "json",
	"package-script-tls-verification-disabled":    "json",
	"template-javascript-url":                     "html",
	"template-raw-html-binding":                   "html",
	"terraform-admin-port-open-to-world":          "hcl",
	"terraform-database-publicly-accessible":      "hcl",
	"terraform-hardcoded-credential":              "hcl",
	"terraform-storage-bucket-public":             "hcl",
	"terraform-storage-encryption-disabled":       "hcl",
	"web-server-directory-listing":                "nginx",
	"web-server-legacy-tls":                       "nginx",
	"web-server-version-exposed":                  "nginx",
}

// examples.json maps rule id -> [code, note], in the file's order.
//
//go:embed examples.json
var examplesJSON []byte

type example struct {
	RuleID string `json:"ruleId"`
	Code   string `json:"code"`
	Note   string `json:"note"`
}

var examples = func() map[string]example {
	var list []example
	if err := json.Unmarshal(examplesJSON, &list); err != nil {
		panic(err)
	}
	byRule := map[string]example{}
	for _, entry := range list {
		byRule[entry.RuleID] = entry
	}
	return byRule
}()

// Options are the inputs of a project file scan: the roots and the ProjectFileScan.
type Options struct {
	// FS reads the files; paths are absolute with `/` separators. CurrentDirectory is process.cwd(), in that form.
	FS               vfs.FS
	CurrentDirectory string
	// CheckedDirectory is the folder the run checks, in the same form; "" is the current directory.
	CheckedDirectory string
	Roots            []string
	// IsIgnored is the settings' isIgnored with the working directory as base; nil without settings.
	IsIgnored              func(file string, subtree bool) bool
	ShouldCheckMarkup      func(file string) bool
	ShouldCheckUrlBindings func(file string) bool
	ShouldCheckKubernetes  func(file string) bool
	// IsChangedFile limits a --staged or --changed-since scan to the changed files; nil reads the whole project.
	IsChangedFile func(file string) bool
	// IncludeUntracked lists non-ignored untracked files as well, as --changed-since does.
	IncludeUntracked bool
}

// Result is the ScanResult of scanProjectFiles and the lines it writes to stderr, in order.
type Result struct {
	ScannedFiles int
	Findings     []*rule.Finding
	// SkippedFiles is nil when the result has no skippedFiles key.
	SkippedFiles []model.SkippedFile
	Stderr       []string
}

type scanner struct {
	options      Options
	fileSystem   *cwdFS
	skippedFiles *jskit.Map[string, model.SkippedFile]
	stderr       []string
}

// ScanProjectFiles is scanProjectFiles: the selected roots can share repository-level configuration files.
func ScanProjectFiles(options Options) Result {
	s := &scanner{options: options, fileSystem: newCwdFS(options), skippedFiles: jskit.NewMap[string, model.SkippedFile]()}
	unverifiedPaths := jskit.NewSet[string]()
	lockFiles := jskit.NewMap[string, string]()
	var entries [][2]string
	for _, root := range options.Roots {
		entries = append(entries, s.filesToRead(root, unverifiedPaths, lockFiles)...)
	}
	repositories := filesreview.WorkflowRepositoryWorkflowRepositories(s.fileSystem, lockFiles)
	return s.scanFiles(entries, unverifiedPaths, repositories)
}

// HasInfrastructureFiles reports whether security has files to check in a folder whose sources it cannot. Of options it
// reads FS and CurrentDirectory.
func HasInfrastructureFiles(options Options, root string) bool {
	s := &scanner{options: options, fileSystem: newCwdFS(options)}
	listed := filesci.ListProjectFiles(s.fileSystem, root, nil, false)
	if listed.Failure != nil {
		// The scan of the folder reports the failure.
		return true
	}
	return slices.ContainsFunc(slices.Concat(listed.Files, listed.TopLevelFiles, listed.UnverifiedTrackedFiles), func(file string) bool {
		if isSkippedFile(file) {
			return false
		}
		absolute := tspath.GetNormalizedAbsolutePath(file, options.CurrentDirectory)
		if s.isNamedConfigFile(absolute) || isMarkupFile(absolute) {
			return true
		}
		if !yamlFile.Test(absolute) {
			return false
		}
		text, _ := readScannedFile(absolute, func(string) {}, "")
		return filesindex.IsKubernetesCandidate(text)
	})
}

func (s *scanner) reportPath(absolute string) string {
	return system.RelativePosix(filepath.FromSlash(s.options.CurrentDirectory), filepath.FromSlash(absolute))
}

func (s *scanner) isNamedConfigFile(absolute string) bool {
	baseName := tspath.GetBaseFileName(absolute)
	return filesci.IsEnvFileName(baseName) ||
		filesindex.IsDockerfile(baseName) ||
		IsComposeFile(baseName) ||
		filesindex.IsGithubActionsFile(absolute) ||
		filesci.IsCiPlatformFile(absolute) ||
		filesinjection.IsTerraformFile(baseName) ||
		filesindex.IsJenkinsfile(baseName) ||
		// Relative, so folders above the project (a clone inside ~/nginx/) do not count.
		filesnginx.IsWebServerConfig(s.reportPath(absolute)) ||
		filesindex.IsHostingConfigFile(baseName)
}

// isScannedConfigFile: package.json is read for its scripts but does not by itself make a folder a security scan
// target.
func (s *scanner) isScannedConfigFile(absolute string) bool {
	return s.isNamedConfigFile(absolute) || filesnginx.IsPackageManifest(absolute)
}

func isSkippedFile(absolute string) bool {
	baseName := tspath.GetBaseFileName(absolute)
	return skippedNames[baseName] || skippedName.Test(baseName) ||
		skippedExtensions[strings.ToLower(nodeExtension(baseName))] ||
		slices.Contains(strings.Split(absolute, "/"), "node_modules")
}

// nodeExtension is path.extname of a base name.
func nodeExtension(baseName string) string {
	index := strings.LastIndex(baseName, ".")
	if index <= 0 || baseName == ".." {
		return ""
	}
	return baseName[index:]
}

func isMarkupFile(file string) bool {
	return componentFile.Test(file) || filesci.IsServerTemplateFile(file)
}

func includesMarkupCheck(file string, shouldCheckMarkup func(string) bool) bool {
	return isMarkupFile(file) && (shouldCheckMarkup == nil || shouldCheckMarkup(file))
}

var templateAnalysisNames = map[string]string{
	"raw":  "raw HTML template analysis",
	"url":  "template URL binding analysis",
	"both": "raw HTML template analysis and template URL binding analysis",
}

type templateChecks struct {
	raw, urls bool
	readCheck string
}

func (s *scanner) templateChecksFor(file string) templateChecks {
	raw := includesMarkupCheck(file, s.options.ShouldCheckMarkup)
	urls := componentFile.Test(file) && (s.options.ShouldCheckUrlBindings == nil || s.options.ShouldCheckUrlBindings(file))
	checks := templateChecks{raw: raw, urls: urls}
	switch {
	case raw && urls:
		checks.readCheck = "both"
	case raw:
		checks.readCheck = "raw"
	case urls:
		checks.readCheck = "url"
	}
	return checks
}

// filesToRead is filesToRead: in git, candidate files come from the file checks and
// the token search; outside git every file is eligible. Each entry is [absolute, readPath].
func (s *scanner) filesToRead(root string, unverifiedPaths *jskit.Set[string], lockFiles *jskit.Map[string, string]) [][2]string {
	var isIgnored model.PathPredicate
	if s.options.IsIgnored != nil {
		isIgnored = s.options.IsIgnored
	}
	listed := filesci.ListProjectFiles(s.fileSystem, root, isIgnored, s.options.IncludeUntracked)
	if listed.Failure != nil {
		s.recordUnlistedRoot(cmp.Or(s.reportPath(root), "."), listed.Failure)
		return nil
	}
	isUnchanged := func(file string) bool { return s.options.IsChangedFile != nil && !s.options.IsChangedFile(file) }
	for _, file := range listed.UnverifiedTrackedFiles {
		if isSkippedFile(file) || isUnchanged(file) {
			continue
		}
		unverifiedPaths.Add(s.reportPath(file))
	}
	var topLevelConfig []string
	for _, file := range listed.TopLevelFiles {
		if s.isScannedConfigFile(file) {
			topLevelConfig = append(topLevelConfig, file)
		}
	}
	readPath := func(file string) string {
		if listed.TrackedDirectories != nil {
			if parent, found := listed.TrackedDirectories.Get(tspath.GetDirectoryPath(file)); found && parent.Path != "" {
				return tspath.CombinePaths(parent.Path, tspath.GetBaseFileName(file))
			}
		}
		return file
	}
	// Only a lock file the scan itself may read (tracked, or untracked when requested) pins workflow actions.
	for _, file := range listed.Files {
		absolute := tspath.GetNormalizedAbsolutePath(file, s.options.CurrentDirectory)
		dir := tspath.GetDirectoryPath(absolute)
		if tspath.GetBaseFileName(file) == lockFileName && (dir == workflowsFolder || strings.HasSuffix(dir, "/"+workflowsFolder)) {
			lockFiles.Set(absolute, readPath(file))
		}
	}
	readable := func(selected []string) [][2]string {
		entries := [][2]string{}
		for _, file := range selected {
			if !isSkippedFile(file) {
				entries = append(entries, [2]string{file, readPath(file)})
			}
		}
		return entries
	}
	if s.options.IsChangedFile != nil {
		// A changed-file scan already has a small candidate set and needs no repository-wide token search.
		return readable(slices.DeleteFunc(append(slices.Clone(listed.Files), topLevelConfig...), isUnchanged))
	}
	if !listed.Tracked {
		return readable(listed.Files)
	}
	if len(listed.Files) == 0 {
		return readable(topLevelConfig)
	}
	shouldCheckKubernetes := s.shouldCheckKubernetes()
	eligible := map[string]bool{}
	var undecided []string
	for _, absolute := range listed.Files {
		if s.isScannedConfigFile(absolute) || shouldCheckKubernetes(absolute) ||
			includesMarkupCheck(absolute, s.options.ShouldCheckMarkup) ||
			(componentFile.Test(absolute) && (s.options.ShouldCheckUrlBindings == nil || s.options.ShouldCheckUrlBindings(absolute))) {
			eligible[absolute] = true
		} else if !isSkippedFile(absolute) {
			undecided = append(undecided, absolute)
		}
	}
	// The grep prefilter can inspect other index paths. Use only the validated candidates instead when any tracked
	// parent could resolve outside this workspace.
	var withTokens *jskit.Set[string]
	if !listed.UnsafeTrackedDirectories {
		searched := listed
		searched.Files = undecided
		withTokens = filesci.SearchTrackedText(s.options.FS, root, filesindex.TokenSearchPattern, searched)
	}
	projectFiles := listed.Files
	// A failed prefilter gives no information about the files it would have matched.
	if withTokens != nil {
		projectFiles = nil
		for _, absolute := range listed.Files {
			if eligible[absolute] || withTokens.Has(absolute) {
				projectFiles = append(projectFiles, absolute)
			}
		}
	}
	return readable(append(slices.Clone(projectFiles), topLevelConfig...))
}

// shouldCheckKubernetes is the option, or kubernetesScanFilter() without settings.
func (s *scanner) shouldCheckKubernetes() func(string) bool {
	if s.options.ShouldCheckKubernetes != nil {
		return s.options.ShouldCheckKubernetes
	}
	return func(file string) bool { return yamlFile.Test(file) }
}

func (s *scanner) recordFileSkip(file string, reason string) {
	if s.skippedFiles.Has(file) {
		return
	}
	s.skippedFiles.Set(file, model.SkippedFile{File: file, Reason: reason})
	s.stderr = append(s.stderr, system.TerminalSafe("Note: "+file+": "+reason))
}

// recordUnlistedRoot records a root whose files git was stopped from listing, with the note every checker prints for a
// directory it left out.
func (s *scanner) recordUnlistedRoot(root string, failure error) {
	reason := "Could not list the project files (" + failure.Error() + ")"
	s.skippedFiles.Set(root, model.SkippedFile{File: root, Reason: reason})
	s.stderr = append(s.stderr, system.TerminalSafe("Note: "+root+": "+reason+". Skipped this directory."))
}

// readScannedFile is readScannedFile: the file's text, or false for a missing, oversized, binary or unreadable file.
func readScannedFile(absolute string, noteSkip func(string), templateCheck string) (string, bool) {
	markupKind := "Component"
	if filesci.IsServerTemplateFile(absolute) {
		markupKind = "Template"
	}
	unreadable := func() (string, bool) {
		// One locked or unreadable file is reported as skipped instead of stopping the whole scan.
		if templateCheck != "" {
			noteSkip(markupKind + " could not be read during " + templateAnalysisNames[templateCheck] + ".")
		} else {
			noteSkip("File could not be read during security file analysis.")
		}
		return "", false
	}
	native := filepath.FromSlash(absolute)
	stat, err := observed.Lstat(native)
	if err != nil {
		if os.IsNotExist(err) {
			return "", false
		}
		return unreadable()
	}
	if !stat.Mode().IsRegular() {
		return "", false
	}
	if stat.Size() > maxFileBytes {
		if templateCheck != "" {
			noteSkip(markupKind + " exceeds the 1 MiB analysis limit.")
		}
		return "", false
	}
	file, err := openNoFollow(native)
	observed.Opened(native, err)
	if err != nil {
		if os.IsNotExist(err) || isNoFollowError(err) {
			return "", false
		}
		return unreadable()
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return unreadable()
	}
	if !opened.Mode().IsRegular() || !os.SameFile(stat, opened) {
		return "", false
	}
	if opened.Size() > maxFileBytes {
		if templateCheck != "" {
			noteSkip(markupKind + " exceeds the 1 MiB analysis limit.")
		}
		return "", false
	}
	buffer, err := io.ReadAll(io.LimitReader(file, maxFileBytes+1))
	if err != nil {
		return unreadable()
	}
	if len(buffer) > maxFileBytes {
		if templateCheck != "" {
			noteSkip(markupKind + " exceeds the 1 MiB analysis limit.")
		}
		return "", false
	}
	if slices.Contains(buffer[:min(len(buffer), binarySniffSize)], 0) {
		return "", false
	}
	return system.DecodeUTF8(buffer), true
}

// scanRootOf is the deepest requested root that holds the file; "" for none.
func (s *scanner) scanRootOf(absolute string) string {
	best := ""
	for _, root := range s.options.Roots {
		resolved := tspath.GetNormalizedAbsolutePath(root, s.options.CurrentDirectory)
		relative := system.RelativePosix(filepath.FromSlash(resolved), filepath.FromSlash(absolute))
		if strings.HasPrefix(relative, "..") || filepath.IsAbs(filepath.FromSlash(relative)) {
			continue
		}
		if best == "" || len(resolved) > len(best) {
			best = resolved
		}
	}
	return best
}

// nonDeploymentPath: a container file kept for local work, tests, benchmarks or demonstrations.
var nonDeploymentPath = jsre.MustCompile(`(?:^|[\/._-])(?:testing|tests?|e2e|bench|benchmarks?|ci|dev|development|local|sandbox|playground|demos?|examples?|samples?)(?:[\/._-]|$)`, "i")

// provenWhereDeployed withdraws the proof of container findings in such a path, relative to the repository so that the
// folder a checkout lives in does not count.
func provenWhereDeployed(findings []*rule.Finding, repositoryPath string) []*rule.Finding {
	if !nonDeploymentPath.Test(repositoryPath) {
		return findings
	}
	for _, finding := range findings {
		finding.Delete("confidence")
		finding.Delete("confidenceReason")
	}
	return findings
}

func (s *scanner) findingsFor(file, absolute, text string, repositories filesreview.WorkflowRepositories) []*rule.Finding {
	scanRoot := s.scanRootOf(absolute)
	if scanRoot == "" {
		scanRoot = s.options.CurrentDirectory
	}
	samplePath := repositories.RelativePath(absolute, scanRoot)
	findings := filesindex.CheckSecrets(file, text, &samplePath)
	if filesindex.IsDockerfile(file) {
		beside := filesindex.HasLockfileBeside(s.fileSystem, absolute)
		findings = append(findings, provenWhereDeployed(filesindex.CheckDockerfile(s.fileSystem, file, text, &beside), samplePath)...)
	}
	if IsComposeFile(file) {
		findings = append(findings, provenWhereDeployed(CheckCompose(text, file), samplePath)...)
	}
	if filesindex.IsGithubActionsFile(file) {
		repository := repositories.Workflow(absolute)
		findings = append(findings, filesindex.CheckGithubActions(file, text, &repository)...)
	}
	findings = append(findings, filesci.CheckCiPlatforms(file, text)...)
	if filesinjection.IsTerraformFile(file) {
		findings = append(findings, filesinjection.CheckTerraform(text)...)
	}
	if filesindex.IsJenkinsfile(file) {
		findings = append(findings, filesindex.CheckJenkinsfile(text)...)
	}
	if filesnginx.IsWebServerConfig(file) {
		findings = append(findings, filesnginx.CheckWebServerConfig(text)...)
	}
	if filesindex.IsHostingConfigFile(file) {
		findings = append(findings, filesindex.CheckHostingConfig(file, text)...)
	}
	if filesnginx.IsPackageManifest(file) {
		findings = append(findings, filesnginx.CheckPackageScripts(file, text)...)
	}
	return findings
}

// completeFinding is completeFinding: the file first, the finding's own keys, the contextual reason and the example.
func (s *scanner) completeFinding(file string, finding *rule.Finding, reviewedReason *string) *rule.Finding {
	ruleID := finding.RuleID()
	entry := examples[ruleID]
	contextualReason := ""
	switch {
	case reviewedReason != nil:
		contextualReason = *reviewedReason
	case hasKey(finding, "contextualReason"):
		value, _ := finding.Get("contextualReason")
		contextualReason, _ = value.(string)
	case seccore.IsTestSource(s.fileSystem, s.options.CurrentDirectory, file):
		contextualReason = testSourceText
	}
	completed := rule.EmptyFinding().Set("file", file)
	for _, key := range finding.Keys() {
		if key == "file" {
			continue
		}
		value, _ := finding.Get(key)
		completed.Set(key, value)
	}
	if contextualReason != "" {
		completed.Set("contextualReason", contextualReason)
	}
	language := exampleLanguages[ruleID]
	if language == "" {
		language = "dockerfile"
	}
	completed.Set("example", rule.NewObject().Set("language", language).Set("code", entry.Code).Set("note", entry.Note))
	return completed
}

// hasKey is `finding.key !== undefined`.
func hasKey(finding *rule.Finding, key string) bool {
	value, found := finding.Get(key)
	return found && value != nil && value != rule.Undefined
}

func (s *scanner) scanFiles(entries [][2]string, unverifiedPaths *jskit.Set[string], repositories filesreview.WorkflowRepositories) Result {
	byAbsolute := jskit.NewMap[string, string]()
	for _, entry := range entries {
		byAbsolute.Set(entry[0], entry[1])
	}
	result := Result{}
	shouldCheckKubernetes := s.shouldCheckKubernetes()
	for _, absolute := range byAbsolute.Keys() {
		readPath, _ := byAbsolute.Get(absolute)
		file := s.reportPath(absolute)
		checks := s.templateChecksFor(absolute)
		noteSkip := func(reason string) { s.recordFileSkip(file, reason) }
		text, read := readScannedFile(readPath, noteSkip, checks.readCheck)
		if !read {
			continue
		}
		unverifiedPaths.Delete(file)
		result.ScannedFiles++
		fileFindings := s.findingsFor(file, absolute, text, repositories)
		if checks.urls {
			fileFindings = append(fileFindings, filesnginx.CheckTemplateUrlBindings(s.fileSystem, file, text, noteSkip)...)
		}
		if checks.raw {
			configuration := filesindex.CheckComponentMarkup(file, text)
			fileFindings = append(fileFindings, configuration.Findings...)
			if configuration.SkipReason != "" {
				s.recordFileSkip(file, configuration.SkipReason)
			}
		}
		if shouldCheckKubernetes(absolute) {
			kubernetes := filesindex.CheckKubernetes(text)
			fileFindings = append(fileFindings, kubernetes.Findings...)
			if kubernetes.CoverageNote != "" {
				s.stderr = append(s.stderr, system.TerminalSafe("Note: "+file+": "+kubernetes.CoverageNote))
			}
		}
		if len(fileFindings) == 0 {
			continue
		}
		review := filesreview.FileReviewReason(file, text)
		for _, finding := range fileFindings {
			var reviewed *string
			if review != nil {
				reviewed = review(finding.Line(), finding.RuleID())
			}
			result.Findings = append(result.Findings, s.completeFinding(file, finding, reviewed))
		}
	}
	// Another selected root may have safely read the same path. Keep read and parser skips when present.
	for _, file := range unverifiedPaths.Values() {
		s.recordFileSkip(file, "Tracked file parent could not be verified inside the workspace. Check directory permissions and links.")
	}
	slices.SortStableFunc(result.Findings, func(first, second *rule.Finding) int {
		if order := jskit.LocaleCompare(first.File(), second.File()); order != 0 {
			return order
		}
		return first.Line() - second.Line()
	})
	for _, file := range s.skippedFiles.Keys() {
		skipped, _ := s.skippedFiles.Get(file)
		result.SkippedFiles = append(result.SkippedFiles, skipped)
	}
	result.Stderr = s.stderr
	return result
}

// ScanDockerfiles is scanDockerfiles: the named files only, each of which must be an existing Dockerfile. Of the
// options it reads FS, CurrentDirectory and IsIgnored.
func ScanDockerfiles(options Options, paths []string) (Result, error) {
	var files []string
	for _, path := range paths {
		file := tspath.GetNormalizedAbsolutePath(tspath.NormalizeSlashes(path), options.CurrentDirectory)
		native := filepath.FromSlash(file)
		info, err := observed.Lstat(native)
		if !filesindex.IsDockerfile(tspath.GetBaseFileName(file)) || err != nil || !info.Mode().IsRegular() {
			return Result{}, errors.New("Expected an existing Dockerfile: " + native)
		}
		opened, err := openNoFollow(native)
		if err != nil {
			return Result{}, errors.New("Expected an existing Dockerfile: " + native)
		}
		openedInfo, statErr := opened.Stat()
		_ = opened.Close()
		if statErr != nil || !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) {
			return Result{}, errors.New("Expected an existing Dockerfile: " + native)
		}
		files = append(files, file)
	}
	never := func(string) bool { return false }
	options.ShouldCheckMarkup, options.ShouldCheckKubernetes = never, never
	s := &scanner{options: options, fileSystem: newCwdFS(options), skippedFiles: jskit.NewMap[string, model.SkippedFile]()}
	var entries [][2]string
	for _, file := range files {
		if (options.IsIgnored == nil || !options.IsIgnored(file, false)) && !isSkippedFile(file) {
			entries = append(entries, [2]string{file, file})
		}
	}
	repositories := filesreview.WorkflowRepositoryWorkflowRepositories(s.fileSystem, jskit.NewMap[string, string]())
	return s.scanFiles(entries, jskit.NewSet[string](), repositories), nil
}

// cwdFS resolves relative paths against the working directory, as node:fs does, and carries a scan whose
// CurrentDirectory is process.cwd() for the checks that read it.
type cwdFS struct {
	vfs.FS
	directory string
	scan      *rule.Scan
	program   *rule.Program
}

func newCwdFS(options Options) *cwdFS {
	fileSystem := &cwdFS{FS: options.FS, directory: options.CurrentDirectory}
	fileSystem.scan = &rule.Scan{CurrentDirectory: options.CurrentDirectory, CheckedDirectory: options.CheckedDirectory, FS: fileSystem}
	fileSystem.program = &rule.Program{Scan: fileSystem.scan, FS: fileSystem}
	return fileSystem
}

func (fileSystem *cwdFS) LoadwiseScan() *rule.Scan       { return fileSystem.scan }
func (fileSystem *cwdFS) LoadwiseProgram() *rule.Program { return fileSystem.program }

func (fileSystem *cwdFS) resolve(path string) string {
	return tspath.GetNormalizedAbsolutePath(path, fileSystem.directory)
}

func (fileSystem *cwdFS) FileExists(path string) bool {
	return fileSystem.FS.FileExists(fileSystem.resolve(path))
}

func (fileSystem *cwdFS) ReadFile(path string) (string, bool) {
	return fileSystem.FS.ReadFile(fileSystem.resolve(path))
}

func (fileSystem *cwdFS) DirectoryExists(path string) bool {
	return fileSystem.FS.DirectoryExists(fileSystem.resolve(path))
}

func (fileSystem *cwdFS) GetAccessibleEntries(path string) vfs.Entries {
	return fileSystem.FS.GetAccessibleEntries(fileSystem.resolve(path))
}

func (fileSystem *cwdFS) Stat(path string) vfs.FileInfo {
	return fileSystem.FS.Stat(fileSystem.resolve(path))
}

func (fileSystem *cwdFS) WalkDir(root string, walkFn vfs.WalkDirFunc) error {
	return fileSystem.FS.WalkDir(fileSystem.resolve(root), walkFn)
}

func (fileSystem *cwdFS) Realpath(path string) string {
	return fileSystem.FS.Realpath(fileSystem.resolve(path))
}

func (fileSystem *cwdFS) Chtimes(path string, aTime time.Time, mTime time.Time) error {
	return fileSystem.FS.Chtimes(fileSystem.resolve(path), aTime, mTime)
}
