// Port of lib/maintainability/unused/operator-references.ts.
package analysismodule

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

const maxDocumentBytes = 1024 * 1024

var (
	sourcePath          = jsre.MustCompile(`^(?![-/])(?:[\w.-]+\/)*[\w.-]+\.[cm]?[jt]sx?$`, "")
	nodeInvocation      = jsre.MustCompile(`^\s*(?:\$\s+)?node\s+(?:'([^']+)'|"([^"]+)"|([^\s;&|]+))(?=\s|$)`, "")
	containerInvocation = jsre.MustCompile(`^\s*(?:CMD|ENTRYPOINT|command:|entrypoint:)\s*\[\s*["']?node["']?\s*,\s*["']?([\w./-]+)["']?\s*[,\]]`, "i")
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
	relative := posixNormalize(target)
	adjacent := posixJoin(directory, target)
	if known.Has(relative) && (relative == adjacent || !known.Has(adjacent)) {
		return relative, true
	}
	if !known.Has(relative) && known.Has(adjacent) {
		return adjacent, true
	}
	return "", false
}

func collectMarkdown(text string, directory string, known *jskit.Set[string], commands *jskit.Set[string], mentions *jskit.Set[string]) {
	fence := ""
	shell := false
	for _, line := range documentLineBreak.Split(text) {
		if delimiter := fenceDelimiter.Exec(line); delimiter != nil {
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
			command := nodeInvocation.Exec(span)
			if command == nil && fence != "" {
				continue
			}
			target := span
			if command != nil {
				target = ""
				for group := 1; group < len(command.Groups); group++ {
					if captured, _ := command.Group(group); captured != "" {
						target = captured
						break
					}
				}
			}
			if file, found := localScript(target, directory, known); found {
				if command != nil {
					commands.Add(file)
				} else {
					mentions.Add(file)
				}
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

func operatorReferences(fileSystem vfs.FS, root string, inventory []string, known *jskit.Set[string]) model.OperatorScripts {
	commands := jskit.NewSet[string]()
	mentions := jskit.NewSet[string]()
	containerTargets := jskit.NewSet[string]()
	for _, file := range inventory {
		directory := posixDirname(file)
		if markdownFile.Test(file) {
			collectMarkdown(readSmallFile(fileSystem, root, file), directory, known, commands, mentions)
		} else if containerFile.Test(posixBasename(file)) {
			collectContainerCommands(readSmallFile(fileSystem, root, file), directory, known, containerTargets)
		}
	}
	// Container paths can be remapped by COPY or volumes. Require independent source-side evidence.
	for _, file := range containerTargets.Values() {
		if mentions.Has(file) {
			commands.Add(file)
		}
	}
	return model.OperatorScripts{Commands: commands, Mentions: mentions}
}
