package finish

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontext"
)

const dismissalReason = "Dismissed in .loadwise/dismissed.json"

type dismissalSiteInfo struct {
	finding      *jsv.Object
	line, column int
}

// Apply runs before any filters. Removing even an unrelated occurrence first
// would change every saved identity for a repeated line.
func (d *Dismissals) Apply(findings []*jsv.Object, base string) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	type fileFindings struct {
		absolute string
		sites    []*jsv.Object
	}
	byFile := map[string]*fileFindings{}
	absolutes := map[string]string{}
	var files, directories []string
	for _, finding := range findings {
		file := finding.Str("file")
		if _, seen := absolutes[file]; file == "" || seen {
			continue
		}
		absolute := d.env.Resolve(base, file)
		absolutes[file] = absolute
		files, directories = append(files, absolute), append(directories, d.env.Path.Dirname(absolute))
	}
	d.loadDirectories(directories)
	if !d.Editor && d.env.Sources != nil {
		d.warnInvalidReviews(files)
	}
	for _, finding := range findings {
		file := finding.Str("file")
		if file == "" {
			continue
		}
		absolute := absolutes[file]
		rule := finding.Str("ruleId")
		if reviewProtectedRules[rule] || reportcontext.ReviewProtected(rule) {
			continue
		}
		key := d.key(absolute)
		if !d.Editor && len(d.entries[dismissalKey{key, rule}]) == 0 {
			continue
		}
		if byFile[key] == nil {
			byFile[key] = &fileFindings{absolute: absolute}
		}
		byFile[key].sites = append(byFile[key].sites, finding)
	}
	for _, file := range byFile {
		d.applyFile(file.absolute, file.sites)
	}
}

func (d *Dismissals) applyFile(file string, findings []*jsv.Object) {
	var text string
	var readable bool
	if d.env.Sources != nil {
		text, readable = d.env.Sources.Read(file)
	}
	lines := SplitLines(text)
	type groupKey struct{ rule, lineText string }
	groups := map[groupKey][]dismissalSiteInfo{}
	for _, finding := range findings {
		line, _ := finding.Int("line")
		column, _ := finding.Int("column")
		key := groupKey{finding.Str("ruleId"), flaggedText(lines, line)}
		groups[key] = append(groups[key], dismissalSiteInfo{finding, line, column})
	}
	var scopes scopeLookup
	for key, sites := range groups {
		if len(sites) > 1 && scopes == nil {
			scopes = d.indexScopes(file, text, lines)
		}
		entries := d.entries[dismissalKey{d.key(file), key.rule}]
		suffix := occurrenceSuffix(sites, lines, scopes)
		for index, site := range sites {
			occurrence := fmt.Sprintf("%d/%d%s", index+1, len(sites), suffix)
			if d.Editor {
				site.finding.Set("dismissalOccurrence", occurrence)
				continue
			}
			if markMatchingDismissals(entries, key.lineText, readable, occurrence) {
				site.finding.Set("contextualReason", dismissalReason)
				WithdrawConfirmation(site.finding)
				d.count++
			}
		}
	}
}

// A finding counts once, but every matching entry must be marked for the unused audit.
func markMatchingDismissals(entries []*savedDismissal, lineText string, readable bool, occurrence string) bool {
	matched := false
	for _, entry := range entries {
		if entry.matches(lineText, readable, occurrence) {
			matched = true
			entry.used = true
		}
	}
	return matched
}

func (entry *savedDismissal) matches(lineText string, readable bool, occurrence string) bool {
	if entry.lineText == nil {
		return true
	}
	if !readable || *entry.lineText != lineText {
		return false
	}
	// Legacy line-only entries cannot distinguish duplicate statements.
	if entry.occurrence == "" {
		return occurrence == "1/1"
	}
	return entry.occurrence == occurrence
}

func flaggedText(lines []string, line int) string {
	if line < 1 || line > len(lines) {
		return ""
	}
	return jskit.Trim(lines[line-1])
}

// Each context is itself a JSON string, as in editor diagnostic anchors.
func occurrenceSuffix(sites []dismissalSiteInfo, lines []string, scopes scopeLookup) string {
	if len(sites) < 2 {
		return ""
	}
	slices.SortStableFunc(sites, func(left, right dismissalSiteInfo) int {
		if left.line != right.line {
			return left.line - right.line
		}
		return left.column - right.column
	})
	contexts := make([]string, len(sites))
	seen := map[string]bool{}
	for index, site := range sites {
		context := jsv.MustStringify([]any{scopes(site.line, site.column), flaggedText(lines, site.line-1), site.column, flaggedText(lines, site.line+1)}, 0)
		contexts[index] = context
		seen[context] = true
	}
	digest := sha256.New()
	digest.Write([]byte(jsv.MustStringify(contexts, 0)))
	if len(seen) < len(sites) {
		for line := max(1, sites[0].line); line <= min(len(lines), sites[len(sites)-1].line); line++ {
			digest.Write([]byte("\n" + flaggedText(lines, line)))
		}
	}
	return "#" + hex.EncodeToString(digest.Sum(nil))
}
