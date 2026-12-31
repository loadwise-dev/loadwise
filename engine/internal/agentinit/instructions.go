package agentinit

// The project instructions in AGENTS.md and the import of them in CLAUDE.md.

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
	"github.com/loadwise-dev/loadwise/engine/internal/tomledit"
)

const (
	agentsFile   = "AGENTS.md"
	claudeFile   = "CLAUDE.md"
	claudeImport = "@AGENTS.md"
)

var instructionMarkers = markers{"<!-- " + toolName + ":agent:start -->", "<!-- " + toolName + ":agent:end -->"}

func newlineOf(text string) string {
	if strings.Contains(text, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func withBlock(existing, block string) string {
	newline := newlineOf(existing)
	normalized := strings.ReplaceAll(strings.ReplaceAll(block, "\r\n", "\n"), "\n", newline)
	if jskit.Trim(existing) == "" {
		return normalized + newline
	}
	if replaced, found := replaceBlocks(existing, instructionMarkers, &normalized); found {
		return replaced
	}
	return tomledit.WithoutTrailingLineFeeds(existing) + newline + newline + normalized + newline
}

func withClaudeImport(existing string, exists bool) string {
	if !exists {
		return claudeImport + "\n"
	}
	for line := range strings.SplitSeq(existing, "\n") {
		if jskit.Trim(line) == claudeImport {
			return existing
		}
	}
	newline := newlineOf(existing)
	separator := ""
	if jskit.Trim(existing) != "" {
		separator = newline + newline
	}
	return tomledit.WithoutTrailingLineFeeds(existing) + separator + claudeImport + newline
}

// isSameFile: a CLAUDE.md linked to AGENTS.md already shows the block; importing would append a self-import.
func isSameFile(first, second string) bool {
	firstInfo, firstErr := observed.Stat(first)
	secondInfo, secondErr := observed.Stat(second)
	return firstErr == nil && secondErr == nil && os.SameFile(firstInfo, secondInfo)
}

// isInstructionLink: renaming just AGENTS.md would split an intentional two-name setup. Only these two direct
// directory entries may share the file; all other links stay refused.
func isInstructionLink(name string, original os.FileInfo) bool {
	current, err := lstatIfPresent(name)
	if err != nil || current == nil || !current.Mode().IsRegular() || !os.SameFile(current, original) {
		return false
	}
	links, err := fixhistory.LinkCount(name)
	return err == nil && links == 2
}

// flushFile is replaced by the test of a failed flush.
var flushFile = (*os.File).Sync

func writeInstructionBytes(file *os.File, content []byte) error {
	if _, err := file.WriteAt(content, 0); err != nil {
		return err
	}
	if err := file.Truncate(int64(len(content))); err != nil {
		return err
	}
	return flushFile(file)
}

// writeLinkedInstructions writes in place through both names; false when AGENTS.md and CLAUDE.md are not one file.
func writeLinkedInstructions(agents, previous, next string) (bool, error) {
	original, err := observed.Lstat(agents)
	if err != nil {
		return false, err
	}
	claude := filepath.Join(filepath.Dir(agents), claudeFile)
	if !original.Mode().IsRegular() || !isInstructionLink(agents, original) || !isInstructionLink(claude, original) {
		return false, nil
	}
	// Opening without truncating lets both names be rechecked against the actual descriptor before a byte changes.
	file, err := os.OpenFile(agents, os.O_RDWR|noFollowFlags, 0)
	if err != nil {
		return false, err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil {
		return false, err
	}
	if !os.SameFile(opened, original) || !isInstructionLink(agents, opened) || !isInstructionLink(claude, opened) {
		return false, refusal("Refusing to update changed instruction links.")
	}
	before, err := io.ReadAll(file)
	if err != nil {
		return false, err
	}
	if !bytes.Equal(before, []byte(previous)) {
		return false, refusal("Project instructions changed before update.")
	}
	if err := writeInstructionBytes(file, []byte(next)); err != nil {
		return false, errors.Join(err, writeInstructionBytes(file, before))
	}
	return true, nil
}

func writeIfChanged(filename string, update func(string, bool) string) (bool, error) {
	existing, exists, err := readEditable(filename)
	if err != nil {
		return false, err
	}
	next := update(existing, exists)
	if exists && next == existing {
		return false, nil
	}
	if exists && filepath.Base(filename) == agentsFile {
		linked, err := writeLinkedInstructions(filename, existing, next)
		if err != nil || linked {
			return linked, err
		}
	}
	return true, fixwrite.WriteFileAtomic(filename, next, nil)
}

// WriteInstructions puts block in the project's AGENTS.md and imports it from CLAUDE.md; directory is where the command
// runs. It returns the files it wrote; an unchanged file is not rewritten.
func WriteInstructions(directory, block string) ([]string, error) {
	root := fixhistory.FindProjectRoot(directory)
	resolvedRoot, err := fixwrite.RealTarget(root)
	if err != nil {
		return nil, err
	}
	updates := []struct {
		name   string
		update func(string, bool) string
	}{
		{agentsFile, func(existing string, _ bool) string { return withBlock(existing, block) }},
		{claudeFile, withClaudeImport},
	}
	// Both are read before either is written, so an unreadable one leaves the project as it was.
	for _, target := range updates {
		if _, _, err := readEditable(filepath.Join(root, target.name)); err != nil {
			return nil, err
		}
	}
	written := []string{}
	for _, target := range updates {
		filename := filepath.Join(root, target.name)
		resolved, err := fixwrite.RealTarget(filename)
		if err != nil {
			return written, err
		}
		if leavesRoot(relativePath(resolvedRoot, resolved)) {
			return written, refusal("Refusing to write " + target.name + " outside project root: " + filename)
		}
		if target.name == claudeFile && isSameFile(filename, filepath.Join(root, agentsFile)) {
			continue
		}
		changed, err := writeIfChanged(filename, target.update)
		if err != nil {
			return written, err
		}
		if changed {
			written = append(written, filename)
		}
	}
	return written, nil
}

// Block is the managed block of AGENTS.md around the review instructions.
func Block(mode, instructions string) string {
	return strings.Join([]string{instructionMarkers.start, "## " + toolName, "Mode: " + mode, instructions, instructionMarkers.end}, "\n\n")
}
