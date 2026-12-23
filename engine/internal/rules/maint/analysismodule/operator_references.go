package analysismodule

import (
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const maxDocumentBytes = 1024 * 1024

var (
	sourcePath          = jsre.MustCompile(`^(?![-/])(?:[\w.-]+\/)*[\w.-]+\.[cm]?[jt]sx?$`, "")
	nodeInvocation      = jsre.MustCompile(`^\s*(?:\$\s+)?node\s+(?:'([^']+)'|"([^"]+)"|([^\s;&|]+))(?=\s|$)`, "")
	containerInvocation = jsre.MustCompile(`^\s*(?:CMD|ENTRYPOINT|command:|entrypoint:)\s*\[\s*["']?(?:node|bun)["']?\s*,\s*["']?([\w./-]+)["']?\s*[,\]]`, "i")
	fenceDelimiter      = jsre.MustCompile("^ {0,3}(`{3,}|~{3,})", "")
	shellFenceInfo      = jsre.MustCompile(`^(?:sh|bash|shell|console|zsh|powershell|pwsh|cmd|bat|text|plaintext)?$`, "i")
	shellBreakout       = jsre.MustCompile(`<<|(?:^|[;&|])\s*(?:cd|pushd|popd|Set-Location)\b`, "i")
	inlineCodeSpan      = jsre.MustCompile("`([^`\\n]+)`", "g")
	markdownFile        = jsre.MustCompile(`\.md$`, "i")
	containerFile       = jsre.MustCompile(`^(?:Dockerfile(?:\.[\w-]+)?|(?:docker-)?compose(?:\.[\w-]+)?\.ya?ml)$`, "i")
	documentLineBreak   = jsre.MustCompile(`\r?\n`, "")
)

// readSmallFile: a missing, oversized or unreadable file reads as the empty text, like `ts.sys.getFileSize` giving 0.
func readSmallFile(fileSystem vfs.FS, root string, file string) string {
	absolute := platformJoin(root, file)
	if size, _ := fileSizeOf(fileSystem, absolute); size > maxDocumentBytes {
		return ""
	}
	text, _ := fileSystem.ReadFile(absolute)
	return text
}

// fileSizeOf is `ts.sys.getFileSize(path)`: the size of a regular file, 0 for anything else.
func fileSizeOf(fileSystem vfs.FS, absolute string) (int, bool) {
	info := fileSystem.Stat(absolute)
	if info == nil || !info.Mode().IsRegular() {
		return 0, false
	}
	return int(info.Size()), true
}

// A path in a runbook can use either the project root or the document's directory.
// Ambiguous destinations cannot establish a reference to either file. ok is false for undefined.
func localScript(target string, directory string, known *jskit.Set[string]) (string, bool) {
	if target == "" || !sourcePath.Test(target) || containsSegment(target, "..") {
		return "", false
	}
	relative := nodepath.Posix.Normalize(target)
	adjacent := nodepath.Posix.Join(directory, target)
	if known.Has(relative) && (relative == adjacent || !known.Has(adjacent)) {
		return relative, true
	}
	if !known.Has(relative) && known.Has(adjacent) {
		return adjacent, true
	}
	return "", false
}

// spanTarget is the script a code span names and whether it is run with node. A fenced line that runs nothing with
// node is not considered.
func spanTarget(span string, fenced bool) (target string, invoked bool, considered bool) {
	command := nodeInvocation.Exec(span)
	if command == nil {
		return span, false, !fenced
	}
	for group := 1; group < len(command.Groups); group++ {
		if captured, _ := command.Group(group); captured != "" {
			return captured, true, true
		}
	}
	return "", true, true
}

func markdownFence(line string) *jsre.Match {
	// Inline spans commonly contain backticks away from the start of a line.
	start := strings.TrimLeft(line, " ")
	if !strings.HasPrefix(start, "```") && !strings.HasPrefix(start, "~~~") {
		return nil
	}
	return fenceDelimiter.Exec(line)
}

func collectMarkdown(text string, directory string, known *jskit.Set[string], commands *jskit.Set[string], mentions *jskit.Set[string]) {
	fence := ""
	shell := false
	for raw := range strings.Lines(text) {
		// Outside a shell fence only inline code and fence markers matter.
		if (fence == "" || !shell) && !strings.ContainsAny(raw, "`~") {
			continue
		}
		line, terminated := strings.CutSuffix(raw, "\n")
		if terminated {
			line = strings.TrimSuffix(line, "\r")
		}
		if delimiter := markdownFence(line); delimiter != nil {
			info := jskit.Trim(line[len(delimiter.Groups[0]):])
			marker, _ := delimiter.Group(1)
			if fence == "" {
				fence = marker
				shell = shellFenceInfo.Test(info)
			} else if strings.HasPrefix(marker, fence) && info == "" {
				fence = ""
			}
			continue
		}
		// Later lines may be heredoc contents or run in a different directory.
		if fence != "" && shellBreakout.Test(line) {
			shell = false
		}
		// Every sourcePath suffix contains lowercase js or ts after a dot.
		// Process fences and shell state first, even on lines without a path.
		_, afterDot, dotted := strings.Cut(line, ".")
		if !dotted || (!strings.Contains(afterDot, "js") && !strings.Contains(afterDot, "ts")) {
			continue
		}
		spans := []string{}
		if fence == "" {
			for _, match := range inlineCodeSpan.All(line) {
				span, _ := match.Group(1)
				spans = append(spans, span)
			}
		}
		if fence != "" && shell {
			spans = append(spans, line)
		}
		for _, span := range spans {
			target, invoked, considered := spanTarget(span, fence != "")
			if !considered {
				continue
			}
			file, found := localScript(target, directory, known)
			if !found {
				continue
			}
			if invoked {
				commands.Add(file)
			} else {
				mentions.Add(file)
			}
		}
	}
}

func collectContainerCommands(text string, directory string, known *jskit.Set[string], targets *jskit.Set[string]) {
	for _, line := range documentLineBreak.Split(text) {
		invocation := containerInvocation.Exec(line)
		if invocation == nil {
			continue
		}
		target, _ := invocation.Group(1)
		if destination, found := localScript(target, directory, known); found {
			targets.Add(destination)
		}
	}
}

// documentReferences is what one runbook or deployment file names.
type documentReferences struct {
	commands, mentions, targets *jskit.Set[string]
	worker                      *model.ModuleImport
}

func readDocumentReferences(fileSystem vfs.FS, root string, file string, known *jskit.Set[string]) documentReferences {
	references := documentReferences{
		commands: jskit.NewSet[string](), mentions: jskit.NewSet[string](), targets: jskit.NewSet[string](),
	}
	directory := nodepath.Posix.Dirname(file)
	text := readSmallFile(fileSystem, root, file)
	if markdownFile.Test(file) {
		collectMarkdown(text, directory, known, references.commands, references.mentions)
	} else if field, ok := deploymentFields[nodepath.Posix.Basename(file)]; ok {
		references.collectDeploymentTargets(platformJoin(root, file), field, text, directory, known)
	} else {
		collectContainerCommands(text, directory, known, references.targets)
	}
	return references
}

// operatorReferences reads up to `workers` documents at once and merges them in inventory order.
func operatorReferences(fileSystem vfs.FS, root string, inventory []string, known *jskit.Set[string], workers int) model.OperatorScripts {
	documents := filterFiles(inventory, func(file string) bool {
		name := nodepath.Posix.Basename(file)
		_, config := deploymentFields[name]
		return (config || markdownFile.Test(file) || containerFile.Test(name)) && !containsSegment(file, "node_modules")
	})
	perDocument := make([]documentReferences, len(documents))
	forEachInParallel(len(documents), workers, func(index int) {
		perDocument[index] = readDocumentReferences(fileSystem, root, documents[index], known)
	})
	commands := jskit.NewSet[string]()
	mentions := jskit.NewSet[string]()
	containerTargets := jskit.NewSet[string]()
	var configuredBy map[string]string
	var runtimeImports []model.ModuleImport
	for index, references := range perDocument {
		if references.worker != nil {
			runtimeImports = append(runtimeImports, *references.worker)
		}
		addAll(commands, references.commands)
		addAll(mentions, references.mentions)
		for _, target := range references.targets.Values() {
			if configuredBy == nil {
				configuredBy = make(map[string]string)
			}
			if configuredBy[target] == "" {
				configuredBy[target] = documents[index]
			}
			if containerFile.Test(nodepath.Posix.Basename(documents[index])) {
				containerTargets.Add(target)
			}
		}
	}
	// Container paths can be remapped by COPY or volumes. Require independent source-side evidence.
	for _, file := range containerTargets.Values() {
		if mentions.Has(file) {
			commands.Add(file)
		}
	}
	return model.OperatorScripts{Commands: commands, Mentions: mentions, ConfiguredBy: configuredBy, RuntimeImports: runtimeImports}
}

func addAll(target *jskit.Set[string], source *jskit.Set[string]) {
	for _, value := range source.Values() {
		target.Add(value)
	}
}

// forEachInParallel runs work(0..count-1) on up to `workers` goroutines. A panic of work reaches the caller, the one of
// the lowest index first, as a serial loop would report it.
func forEachInParallel(count int, workers int, work func(index int)) {
	workers = max(1, min(workers, runtime.GOMAXPROCS(0), count))
	failures := make([]any, count)
	var next atomic.Int64
	var wait sync.WaitGroup
	for range workers {
		wait.Go(func() {
			for index := int(next.Add(1)) - 1; index < count; index = int(next.Add(1)) - 1 {
				func() {
					defer func() { failures[index] = recover() }()
					work(index)
				}()
			}
		})
	}
	wait.Wait()
	for _, failure := range failures {
		if failure != nil {
			panic(failure)
		}
	}
}

// startOperatorReferences reads the documents beside the source analysis, which they do not depend on, and returns the
// function that waits for the result. A host without scan workers reads them only when asked.
func startOperatorReferences(fileSystem vfs.FS, host ScanHost, root string, inventory []string, sourceFiles []string) func() model.OperatorScripts {
	// Copies, so nothing the scan does with its own lists can reach the reading goroutines.
	documentNames := slices.Clone(inventory)
	known := jskit.NewSet(sourceFiles...)
	read := func() model.OperatorScripts {
		return operatorReferences(fileSystem, root, documentNames, known, host.WorkerLimit)
	}
	if host.NewWorkerFS == nil || host.WorkerLimit < 2 {
		return read
	}
	var result model.OperatorScripts
	var failure any
	var wait sync.WaitGroup
	wait.Go(func() {
		defer func() { failure = recover() }()
		result = read()
	})
	return func() model.OperatorScripts {
		wait.Wait()
		if failure != nil {
			panic(failure)
		}
		return result
	}
}
