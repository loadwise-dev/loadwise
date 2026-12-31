package engine

import (
	"bytes"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
)

func canPreviewIdentifiers(request *protocol.MaintRequest) bool {
	return request.Options.IndexIdentifiers && request.Options.PreviewIdentifiers &&
		request.Inventory != nil && len(request.InventorySkips) == 0 &&
		request.ChangedFiles == nil && request.Options.InScope == nil &&
		len(request.Policy.Exclude) == 0 && request.Policy.Ignored == nil && request.Policy.IgnoredSubtrees == nil
}

// Limit repeated searches of the project text on unusually large reports. The caller
// uses its ordinary disk lookup for any name that has no entry in the reply.
const maxPreviewAnchors = 64

const maxWitnessesPerName = 2

// Long-parameter-list findings point at the method name. Extra plain names are harmless:
// Node only asks about private methods and still guards any unfamiliar or escaped spelling.
func previewName(text string, lines core.ECMALineStarts, finding *rule.Finding) string {
	if !strings.Contains(text, "private") || finding.Line() < 1 || finding.Column() < 1 {
		return ""
	}
	start := scanner.ComputePositionOfLineAndUTF16Character(lines, finding.Line()-1, core.UTF16Offset(finding.Column()-1), text, true)
	suffix := text[start:]
	for offset, character := range suffix {
		if !scanner.IsIdentifierPart(character) {
			return suffix[:offset]
		}
	}
	return suffix
}

// Read only the already analyzed snapshot. Missing entries and unsupported encodings
// cannot prove that a name was absent, including in declaration files.
func previewText(files *kindFS, root, file string) (string, bool) {
	entry, found := files.contents.Load(filepath.ToSlash(filepath.Join(root, file)))
	if !found {
		return "", false
	}
	content := entry.(*fileContent)
	if !content.ok || bytes.HasPrefix(content.raw, []byte("\xff\xfe")) || bytes.HasPrefix(content.raw, []byte("\xfe\xff")) {
		return "", false
	}
	return content.text, content.isValidUTF8()
}

// identifierWitnesses returns [name, inventory files] pairs. The owner can be one
// of the matches. Two distinct files suffice to prove a use outside any one owner.
// For a plain name, substring search is identical to searching the identifier index.
func identifierWitnesses(files *kindFS, request *protocol.MaintRequest, findings []*rule.Finding) [][2]any {
	manifest := filepath.ToSlash(filepath.Join(request.Root, "package.json"))
	if !maintanalysis.IsPrivateManifest(files, manifest) {
		return nil
	}
	var names []string
	lineStartsByFile := map[string]core.ECMALineStarts{}
	anchors := 0
	for _, finding := range findings {
		if finding.RuleID() != "long-parameter-list" || !isSourceInput(finding.File()) {
			continue
		}
		anchors++
		if anchors > maxPreviewAnchors {
			return nil
		}
		text, covered := previewText(files, request.Root, finding.File())
		if !covered {
			return nil
		}
		if !strings.Contains(text, "private") || finding.Line() < 1 || finding.Column() < 1 {
			continue
		}
		lines, cached := lineStartsByFile[finding.File()]
		if !cached {
			lines = core.ComputeECMALineStarts(text)
			lineStartsByFile[finding.File()] = lines
		}
		if name := previewName(text, lines, finding); name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}
	// Search contiguous parts of the inventory at once. The first witnesses of a name are among the first
	// maxWitnessesPerName distinct witnesses of each part, so merging the parts in order keeps the serial answer.
	inventory := request.Inventory
	parts := make([]witnessPart, min(runtime.GOMAXPROCS(0), max(1, len(inventory)/witnessFilesPerPart)))
	var wait parallel.Group
	for index := range parts {
		part := &parts[index]
		wait.Go(func() {
			part.search(files, request.Root, inventory[len(inventory)*index/len(parts):len(inventory)*(index+1)/len(parts)], names)
		})
	}
	wait.Wait()
	matches := make([][]string, len(names))
	for _, part := range parts {
		if !part.covered {
			return nil
		}
		part.addTo(matches)
	}
	entries := make([][2]any, len(names))
	for index, name := range names {
		entries[index] = [2]any{name, matches[index]}
	}
	return entries
}

// addTo adds this part's witnesses of each name to those of the earlier parts.
func (part *witnessPart) addTo(matches [][]string) {
	for index, found := range part.matches {
		for _, file := range found {
			if len(matches[index]) < maxWitnessesPerName && !slices.Contains(matches[index], file) {
				matches[index] = append(matches[index], file)
			}
		}
	}
}

const witnessFilesPerPart = 512

// witnessPart is the witness search over one part of the inventory.
type witnessPart struct {
	covered bool
	matches [][]string
}

func (part *witnessPart) search(files *kindFS, root string, inventory, names []string) {
	part.matches = make([][]string, len(names))
	for _, file := range inventory {
		if !sourceInputPattern.MatchString(filepath.Ext(file)) {
			continue
		}
		text, covered := previewText(files, root, file)
		if !covered {
			return
		}
		for index, name := range names {
			if len(part.matches[index]) < maxWitnessesPerName && strings.Contains(text, name) && !slices.Contains(part.matches[index], file) {
				part.matches[index] = append(part.matches[index], file)
			}
		}
	}
	part.covered = true
}
