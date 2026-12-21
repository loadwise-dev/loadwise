// Port of trpc-moves.ts and of the tRPC half of lib/performance/contracts/cli.ts.
package contracts

import (
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

var scriptExtension = jsre.MustCompile(`\.[cm]?[jt]s$`, "")

// sideReader is ReadSource.
type sideReader func(side string, file string) (string, bool)

// moduleTrace records what a module reader looked at and what it could not read.
type moduleTrace struct {
	dependencies *jskit.Set[string]
	unreadable   *jskit.Set[string]
}

// trpcModuleReader reads the module a specifier names; a known file that cannot be read is never replaced by a
// lower-priority index.ts.
func trpcModuleReader(read sideReader, exists func(side, file string) bool, trace *moduleTrace) moduleReader {
	return func(side string, fromFile string, specifier string) (moduleSource, bool) {
		joined := scriptExtension.Replace(posixJoin(path.Dir(fromFile), specifier), func(*jsre.Match) string { return "" })
		for _, candidate := range []string{joined + ".ts", joined + "/index.ts"} {
			if trace != nil {
				trace.dependencies.Add(candidate)
			}
			if text, ok := read(side, candidate); ok {
				return moduleSource{file: candidate, text: text}, true
			}
			if exists(side, candidate) {
				if trace != nil {
					trace.unreadable.Add("tRPC module " + specifier + " from " + fromFile + " is unavailable.")
				}
				break
			}
		}
		return moduleSource{}, false
	}
}

func exportIdentity(exported routerExportSignature) string {
	return strconv.Quote(exported.name) + " " + exported.signature
}

// movedTrpcExports are the exports of deleted files that exactly one newly introduced export replaces, by file.
func movedTrpcExports(deleted, changed []string, baseline map[string]bool, read sideReader, readModule moduleReader) map[string]map[string]bool {
	type routerExport struct{ file, name string }
	removed := jskit.NewMap[string, *routerExport]()
	for _, file := range deleted {
		text, ok := read("old", file)
		if !ok || !strings.Contains(text, "export") {
			continue
		}
		for _, exported := range trpcRouterSignatures(text, file, "old", readModule) {
			identity := exportIdentity(exported)
			if removed.Has(identity) {
				removed.Set(identity, nil)
			} else {
				removed.Set(identity, &routerExport{file: file, name: exported.name})
			}
		}
	}
	moved := map[string]map[string]bool{}
	if removed.Len() == 0 {
		return moved
	}
	destinations := map[string]int{}
	for _, file := range changed {
		text, ok := read("new", file)
		if !ok || !strings.Contains(text, "export") {
			continue
		}
		oldText, readable := "", true
		if baseline[file] {
			oldText, readable = read("old", file)
		}
		if !readable {
			continue
		}
		oldExports := trpcExportNames(oldText, file)
		if oldExports == nil {
			continue
		}
		for _, exported := range trpcRouterSignatures(text, file, "new", readModule) {
			if oldExports.Has(exported.name) {
				continue
			}
			identity := exportIdentity(exported)
			if prior, _ := removed.Get(identity); prior != nil {
				destinations[identity]++
			}
		}
	}
	for _, identity := range removed.Keys() {
		prior, _ := removed.Get(identity)
		if prior == nil || destinations[identity] != 1 {
			continue
		}
		if moved[prior.file] == nil {
			moved[prior.file] = map[string]bool{}
		}
		moved[prior.file][prior.name] = true
	}
	return moved
}

// formatRun is what the tRPC and Protobuf comparisons share: the files of a format and who has them.
type formatRun struct {
	run                *comparisonRun
	files              []string
	baseline, worktree map[string]bool
	read               sideReader
	compared           map[string]bool
	incomplete         bool
}

func (f *formatRun) exists(side string, file string) bool {
	if side == "old" {
		return f.baseline[file]
	}
	return f.worktree[file] && !f.run.deleted[file]
}

func (f *formatRun) changedFile(file string) bool {
	return f.run.changed[file] || f.run.deleted[file]
}

func (f *formatRun) print(message string) {
	f.run.report.Stderr = append(f.run.report.Stderr, system.TerminalSafe(message))
}

func (f *formatRun) unavailable(file string, reason string) {
	f.incomplete = true
	f.print(file + ": " + reason)
}

func (f *formatRun) router(file string, oldText string, readable bool, moved map[string]bool) []*rule.Finding {
	if !readable {
		f.unavailable(file, "tRPC baseline source is unavailable.")
		return nil
	}
	if !strings.Contains(oldText, "export") {
		return nil
	}
	newText, hasNew := "", true
	if !f.run.deleted[file] {
		newText, hasNew = f.read("new", file)
	}
	trace := &moduleTrace{dependencies: jskit.NewSet(file), unreadable: jskit.NewSet[string]()}
	readModule := trpcModuleReader(f.read, f.exists, trace)
	affected := func() bool { return slices.ContainsFunc(trace.dependencies.Values(), f.changedFile) }
	if !hasNew {
		if !f.run.changed[file] {
			traceBaselineTrpcModules(oldText, file, readModule)
		}
		if affected() {
			f.unavailable(file, "tRPC router source is unavailable.")
		}
		return nil
	}
	compared := compareTrpc(oldText, newText, file, readModule, moved)
	if !affected() {
		return nil
	}
	f.compared[file] = true
	f.incomplete = f.incomplete || trace.unreadable.Len() > 0 || len(compared.incomplete) > 0
	reasons := jskit.NewSet(compared.incomplete...)
	for _, reason := range append(slices.Clone(trace.unreadable.Values()), compared.unknown...) {
		reasons.Add(reason)
	}
	for _, reason := range reasons.Values() {
		f.print(file + ": " + reason)
	}
	for _, finding := range compared.findings {
		finding.Set("file", file)
	}
	return compared.findings
}

func (f *formatRun) trpcFindings() []*rule.Finding {
	var deleted, changed, baselineFiles []string
	for _, file := range f.files {
		switch {
		case f.run.deleted[file]:
			deleted = append(deleted, file)
		case f.run.changed[file]:
			changed = append(changed, file)
		}
		if f.baseline[file] {
			baselineFiles = append(baselineFiles, file)
		}
	}
	var moved map[string]map[string]bool
	if err := contractPanic(func() {
		moved = movedTrpcExports(deleted, changed, f.baseline, f.read, trpcModuleReader(f.read, f.exists, nil))
	}); err != nil {
		f.unavailable("tRPC", err.Error())
	}
	var findings []*rule.Finding
	f.run.readManyAtBase(baselineFiles, func(file string, text string, readable bool) {
		f.run.remember(file, text, readable)
		if err := contractPanic(func() { findings = append(findings, f.router(file, text, readable, moved[file])...) }); err != nil {
			f.unavailable(file, err.Error())
		}
	})
	return findings
}

// mightUseTrpc is false only where no baseline source can import initTRPC from @trpc/server.
func (run *comparisonRun) mightUseTrpc() bool {
	limit := gitOutputLimit
	result := system.RunGit(run.directory, []string{"grep", "-l", "-z", "-F", "-e", "@trpc/server", "-e", "initTRPC", "-e", `\u`,
		run.base, "--", "*.ts", ":(exclude,glob,icase)**/node_modules/**"}, system.GitRunOptions{UseCwd: true, MaxBuffer: &limit})
	if !result.OK {
		// grep exits 1 for no matches. A Git failure must not be treated as proof of absence.
		return result.Status == nil || *result.Status != 1 || result.Stderr != ""
	}
	var candidates []string
	for _, match := range splitNul(result.Stdout) {
		candidates = append(candidates, strings.TrimPrefix(match, run.base+":"))
	}
	// An excluded path reads as unavailable, which cannot rule tRPC out.
	if slices.ContainsFunc(candidates, excludedContractPath) {
		return true
	}
	found := false
	run.readManyAtBase(candidates, func(file string, text string, readable bool) {
		if found {
			return
		}
		run.remember(file, text, readable)
		if !readable {
			found = true
			return
		}
		if err := contractPanic(func() { found = hasTrpcInitializerImport(text, file) }); err != nil {
			found = true
		}
	})
	return found
}
