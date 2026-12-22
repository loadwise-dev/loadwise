package source

import (
	"strconv"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/coreautofocustemplate"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/a11y/corerules"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// autoplayAttribute is the sticky /autoplay…/iy pattern, anchored at the attribute.
var autoplayAttribute = jsre.MustCompile(
	`^autoplay(?:[\t\n\f\r ]*=[\t\n\f\r ]*(?:"[^"]*"|'[^']*'|[^\t\n\f\r "'=<>`+"`"+`]+))?(?=[\t\n\f\r />])`, "i")

// controlledAutoplayReview is media-rules.ts controlledAutoplayReview.
const controlledAutoplayReview = "Playback controls are present. Review whether the media should start by itself."

type autoplayOffset struct{ lineStart, offset int }

func locationKey(line int, column int) string {
	return strconv.Itoa(line) + ":" + strconv.Itoa(column)
}

func indexAutoplayOffsets(fileSystem vfs.FS, file string, source string) map[string]autoplayOffset {
	offsets := map[string]autoplayOffset{}
	document := coreautofocustemplate.MarkupDocument(fileSystem, file, source, nil)
	if document == nil {
		return offsets
	}
	locations := map[string]bool{}
	for _, finding := range corerules.CheckMarkupInFileSystem(fileSystem, document) {
		if finding.RuleID() == "a11y-media-autoplay" && finding.String("contextualReason") == controlledAutoplayReview {
			locations[locationKey(finding.Line(), finding.Column())] = true
		}
	}
	if len(locations) == 0 {
		return offsets
	}
	starts := sitefix.LineStartsOf(source)
	for _, element := range template.WalkElements(document.Roots) {
		location := locationKey(element.Line, element.Column)
		if !locations[location] {
			continue
		}
		autoplay := template.AttributeNamed(element, "autoplay")
		if autoplay == nil || autoplay.Line < 1 || autoplay.Line > len(starts) {
			continue
		}
		lineStart := starts[autoplay.Line-1]
		offsets[location] = autoplayOffset{lineStart: lineStart, offset: lineStart + columnBytes(source[lineStart:], autoplay.Column)}
	}
	return offsets
}

// columnBytes is the byte length of `column - 1` UTF-16 units of the text, counting on past its end.
func columnBytes(text string, column int) int {
	units := column - 1
	if units <= 0 {
		return units
	}
	offset := tsx.ByteOffset(text, units)
	if offset == len(text) {
		if length := tsx.UTF16Len(text); units > length {
			return len(text) + units - length
		}
	}
	return offset
}

type autoplayIndex struct {
	source  string
	offsets map[string]autoplayOffset
}

// autoplayFix is accessibility/site-fixes/media-autoplay.ts. The JavaScript caches an index per loader and file; a
// registry holds one cache, so build a registry per run.
func autoplayFix(fileSystem vfs.FS) sitefix.Builder {
	var cache sync.Map
	return func(input sitefix.Input) *sitefix.Result {
		if ruleID, _ := input.Finding.Get("ruleId").(string); ruleID != "a11y-media-autoplay" {
			return nil
		}
		if reason, _ := input.Finding.Get("contextualReason").(string); reason != controlledAutoplayReview {
			return nil
		}
		file, _ := input.Finding.Get("file").(string)
		line, lineOK := input.Finding.Int("line")
		column, columnOK := input.Finding.Int("column")
		if file == "" || !lineOK || !columnOK || !htmlFile.Test(file) || input.File == nil {
			return nil
		}
		source := input.File.Text
		path := system.AbsolutePath(fileSystem, input.File.Absolute)
		var offsets map[string]autoplayOffset
		if cached, ok := cache.Load(path); ok && cached.(autoplayIndex).source == source {
			offsets = cached.(autoplayIndex).offsets
		} else {
			offsets = indexAutoplayOffsets(fileSystem, path, source)
			cache.Store(path, autoplayIndex{source: source, offsets: offsets})
		}
		target, ok := offsets[locationKey(line, column)]
		if !ok {
			return nil
		}
		// The shared preview renders complete touched lines. Bound their size before it materializes the hunk.
		previewEnd := len(source)
		if rest := source[target.lineStart:]; jskit.Length(rest) > maxPreviewCharacters {
			limit := target.lineStart + tsx.ByteOffset(rest, maxPreviewCharacters)
			previewEnd = strings.LastIndexByte(source[:min(limit+1, len(source))], '\n')
		}
		if previewEnd <= target.offset || target.offset < 0 {
			return nil
		}
		match := autoplayAttribute.Exec(source[target.offset:])
		if match == nil || match.Groups[0] == "" {
			return nil
		}
		token := match.Groups[0]
		end := target.offset + len(token)
		if end > previewEnd {
			return nil
		}
		if !strings.Contains(token, "=") {
			after := strings.TrimLeft(source[end:], "\t\n\f\r ")
			if strings.HasPrefix(after, "=") {
				return nil
			}
		}
		start := target.offset
		// A slash next to an unquoted value becomes part of that value in HTML.
		if end >= len(source) || source[end] != '/' {
			for start > target.lineStart && (source[start-1] == ' ' || source[start-1] == '\t') {
				start--
			}
		}
		return &sitefix.Result{
			Edits:          []sitefix.Edit{{Start: start, End: end}},
			Note:           "Verify users can still start playback using the existing controls.",
			RequiresReview: true,
		}
	}
}
