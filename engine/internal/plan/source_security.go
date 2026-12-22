package plan

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/filesindex"
	"github.com/loadwise-dev/loadwise/engine/internal/secfiles"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const (
	templateRawHtmlRule       = "template-raw-html-binding"
	templateJavaScriptUrlRule = "template-javascript-url"
)

var kubernetesFile = jsre.MustCompile(`\.ya?ml$`, "i")

// SecurityFiles is the project-file scan of a source child with a security report: its result, or the error it
// throws, once the scan has finished.
type SecurityFiles func() (secfiles.Result, error)

// infrastructureProbe is hasInfrastructureFiles of lib/security/files for a check run in cwd.
func infrastructureProbe(fileSystem vfs.FS, cwd string) func(directory string) bool {
	if fileSystem == nil {
		fileSystem = observed.FS()
	}
	options := secfiles.Options{FS: fileSystem, CurrentDirectory: system.NormalizeSlashes(cwd)}
	return func(directory string) bool {
		defer scanservice.EnableGit()()
		return secfiles.HasInfrastructureFiles(options, system.NormalizeSlashes(directory))
	}
}

// childFlagValues are the values of a child's option, in order: `--name value` and `--name=value`.
func childFlagValues(argv []string, name string) []string {
	var values []string
	for index := 0; index < len(argv); index++ {
		switch {
		case argv[index] == name && index+1 < len(argv):
			values = append(values, argv[index+1])
			index++
		case strings.HasPrefix(argv[index], name+"="):
			values = append(values, strings.TrimPrefix(argv[index], name+"="))
		}
	}
	return values
}

// startSecurityFiles is overlapWithEngine(() => security.scanFiles(values, [], workspace)) of checkWithPillars
// (cli-scan.ts) with scanFiles of lib/security/cli.ts: the project-file scan reads no program, so it runs while the
// engine scans them. Nil when the child has no security report.
func (run *sourceRun) startSecurityFiles() SecurityFiles {
	if !slices.Contains(run.source.Commands, "sec") {
		return nil
	}
	// Named files are checked alone, without the project files around them.
	if run.check.Standalone != nil && run.check.Standalone.NamedFiles {
		return func() (secfiles.Result, error) { return secfiles.Result{}, nil }
	}
	ignore := childFlagValues(run.argv, "--ignore")
	settings := run.check.Settings
	cwd := run.cwd
	project := run.source.Project
	if project == "" {
		project = "."
	}
	root := nodePath().Resolve(cwd, project)
	if info, err := observed.Stat(root); err != nil || !info.IsDir() {
		if err != nil {
			return func() (secfiles.Result, error) { return secfiles.Result{}, err }
		}
		root = filepath.Dir(root)
	}
	roots := []string{root}
	if len(childFlagValues(run.argv, "--workspace")) > 0 && run.source.Workspace != nil {
		roots = roots[:0]
		for _, directory := range run.source.Workspace.Packages {
			roots = append(roots, nodePath().Resolve(cwd, directory.Directory))
		}
	}
	for index, directory := range roots {
		roots[index] = system.NormalizeSlashes(directory)
	}
	ruleEnabled := func(ruleID string) func(string) bool {
		ignored := slices.Contains(ignore, ruleID)
		return func(file string) bool {
			return !ignored && (settings == nil || settings.IsRuleEnabled(ruleID, cwd, filepath.FromSlash(file)))
		}
	}
	kubernetes := ruleEnabled(filesindex.KubernetesRule)
	// The session's file system, which answers what the engine already asked about the same folders and files.
	fileSystem := run.options.FS
	if fileSystem == nil {
		fileSystem = observed.FS()
	}
	options := secfiles.Options{
		FS:                     fileSystem,
		CurrentDirectory:       system.NormalizeSlashes(cwd),
		Roots:                  roots,
		ShouldCheckMarkup:      ruleEnabled(templateRawHtmlRule),
		ShouldCheckUrlBindings: ruleEnabled(templateJavaScriptUrlRule),
		ShouldCheckKubernetes:  func(file string) bool { return kubernetesFile.Test(file) && kubernetes(file) },
	}
	if changed := run.check.IsChangedFile; changed != nil {
		options.IsChangedFile = func(file string) bool { return changed(filepath.FromSlash(file)) }
		options.IncludeUntracked = run.check.Values.ChangedSince != nil
	}
	if settings != nil {
		options.IsIgnored = func(file string, subtree bool) bool {
			return settings.IsIgnored(cwd, filepath.FromSlash(file), subtree)
		}
	}
	var (
		result secfiles.Result
		failed error
		done   = make(chan struct{})
	)
	go func() {
		defer close(done)
		defer scanservice.EnableGit()()
		defer func() {
			if recovered := recover(); recovered != nil {
				DebugDetails(run.getenv)
				failed = fmt.Errorf("%v", recovered)
			}
		}()
		result = secfiles.ScanProjectFiles(options)
	}()
	return sync.OnceValues(func() (secfiles.Result, error) {
		<-done
		return result, failed
	})
}
