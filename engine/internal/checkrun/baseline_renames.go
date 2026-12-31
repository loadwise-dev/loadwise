package checkrun

// A baselined finding stays hidden when Git says its file was only renamed or moved since the baseline was committed.
// The finding is fingerprinted as if it still sat at the old path, so its rule and code must be what was recorded.
// Without Git, or for a file Git does not report as renamed, the finding is judged by its current path alone.

import (
	"errors"
	iofs "io/fs"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const (
	renameQueryTimeoutMs = 30_000
	renameOutputLimit    = 16 << 20
)

// renamedClaim is one recorded finding, under the path it was recorded at, that accounts for a finding now elsewhere.
type renamedClaim struct {
	from baselineKey
	to   findingKey
}

// claimRenamed takes from fresh the findings that entries of renamed files account for, and their copies from
// remaining. Git is asked only when a finding is new and a file of an unclaimed entry is gone.
func (c *Context) claimRenamed(baselineFile string, scan baselineScan, document *jsv.Object, fresh []*jsv.Object,
	remaining map[string]float64) ([]*jsv.Object, []renamedClaim) {
	if len(fresh) == 0 {
		return fresh, nil
	}
	entries := recordedEntries(document, scan.pillar, false)
	baseDirectory := c.Env.Path.Dirname(baselineFile)
	absolute := func(relative string) string { return c.Env.Path.Resolve(c.Env.Cwd, baseDirectory, relative) }
	gone := map[string]bool{}
	for _, entry := range entries {
		key := entryKey(entry)
		if remaining[key.text()] > 0 && key.file != "" {
			if _, err := observed.Stat(absolute(key.file)); errors.Is(err, iofs.ErrNotExist) {
				gone[key.file] = true
			}
		}
	}
	if len(gone) == 0 {
		return fresh, nil
	}
	renamedFrom := baselineRenames(baselineFile, baseDirectory)
	var moved []int
	var current, former []*jsv.Object
	currentFile := map[string]string{}
	for index, finding := range fresh {
		file, isText := finding.String("file")
		if !isText {
			continue
		}
		now := scan.absoluteFileOf(file)
		old := renamedFrom[c.Env.RelativePosix(baseDirectory, now)]
		if !gone[old] {
			continue
		}
		before := absolute(old)
		currentFile[before] = now
		located := jsv.NewObject()
		for _, name := range []string{"ruleId", "line", "column", "target"} {
			located.Set(name, finding.Get(name))
		}
		located.Set("file", now)
		earlier := located.Clone()
		earlier.Set("file", before)
		moved, current, former = append(moved, index), append(current, located), append(former, earlier)
	}
	if len(moved) == 0 {
		return fresh, nil
	}
	keys := c.renamedKeys(baseDirectory, current, former, currentFile)
	var claims []renamedClaim
	claimed := map[int]bool{}
	claim := func(position int, from baselineKey) bool {
		if remaining[from.text()] <= 0 {
			return false
		}
		remaining[from.text()]--
		found := keys[position]
		now, _ := current[position].String("file")
		to := findingKey{context: found.context, key: found.key}
		to.key.file = c.Env.RelativePosix(baseDirectory, now)
		to.key.fingerprint = found.moved
		claims = append(claims, renamedClaim{from, to})
		claimed[moved[position]] = true
		return true
	}
	// As for unmoved files, fingerprints claim before the context fallback.
	for position, found := range keys {
		if !claim(position, found.key) && found.exact != found.key.fingerprint {
			claim(position, baselineKey{found.key.ruleID, found.key.file, found.exact})
		}
	}
	byContext := unclaimedBaselineContexts(entries, remaining)
	byText := map[string]baselineKey{}
	for _, entry := range entries {
		byText[entryKey(entry).text()] = entryKey(entry)
	}
	for position, found := range keys {
		if claimed[moved[position]] || found.context == "" {
			continue
		}
		for _, candidate := range byContext[contextKeyText(found.key.ruleID, found.key.file, found.context)] {
			if claim(position, byText[candidate]) {
				break
			}
		}
	}
	var left []*jsv.Object
	for index, finding := range fresh {
		if !claimed[index] {
			left = append(left, finding)
		}
	}
	if left == nil {
		left = []*jsv.Object{}
	}
	return left, claims
}

// renamedKey is a finding's key at its former path, with the fingerprint it has at its current one.
type renamedKey struct {
	key                   baselineKey
	exact, moved, context string
}

// renamedKeys fingerprints the current text of each finding under its former path.
func (c *Context) renamedKeys(baseDirectory string, current, former []*jsv.Object, currentFile map[string]string) []renamedKey {
	normalized := c.normalizedBaselineLines(current)
	read := map[string][]string{}
	rowText := func(file string, line jsv.Value) (string, bool) {
		lines, known := read[file]
		if !known {
			if contents, readable := c.Env.Sources.Read(file); readable {
				lines = finish.SplitLines(contents)
			}
			read[file] = lines
		}
		number, _ := line.(float64)
		if index := int(number) - 1; index >= 0 && index < len(lines) {
			return jskit.Trim(lines[index]), true
		}
		return "", true
	}
	preferred := func(file string, line jsv.Value) (string, bool) {
		if fingerprint, ok := normalized(file, line); ok {
			return fingerprint, true
		}
		return rowText(file, line)
	}
	atFormer := func(text func(string, jsv.Value) (string, bool)) func(string, jsv.Value) (string, bool) {
		return func(file string, line jsv.Value) (string, bool) { return text(currentFile[file], line) }
	}
	fingerprints := c.Env.FindingBaseIDs(former, baseDirectory, atFormer(preferred))
	exact := c.Env.FindingBaseIDs(former, baseDirectory, atFormer(rowText))
	moved := c.Env.FindingBaseIDs(current, baseDirectory, preferred)
	contexts := c.baselineContexts(current)
	keys := make([]renamedKey, len(former))
	for index, finding := range former {
		before, _ := finding.String("file")
		now, _ := current[index].String("file")
		keys[index] = renamedKey{
			key:     baselineKey{finding.Str("ruleId"), c.Env.RelativePosix(baseDirectory, before), fingerprints[index]},
			exact:   exact[index],
			moved:   moved[index],
			context: contexts(now, current[index]),
		}
	}
	return keys
}

// baselineRenames maps each file Git reports as renamed to its former path, both relative to the baseline's folder.
// The comparison is with the commit that last changed the baseline, or HEAD for a baseline not yet committed. Any
// failure answers none.
func baselineRenames(baselineFile, baseDirectory string) map[string]string {
	defer scanservice.EnableGit()()
	timeout, limit := renameQueryTimeoutMs, renameOutputLimit
	ask := func(args ...string) (string, bool) {
		result := system.RunGit(baseDirectory, args, system.GitRunOptions{TimeoutMs: &timeout, MaxBuffer: &limit})
		return result.Stdout, result.OK
	}
	base := "HEAD"
	if recorded, ok := ask("log", "-1", "--no-show-signature", "--format=%H", "--", baselineFile); ok && strings.TrimSpace(recorded) != "" {
		base = strings.TrimSpace(recorded)
	}
	listed, ok := ask("diff", "--name-status", "-z", "--find-renames", "--diff-filter=R", "--relative", "--no-ext-diff",
		"--end-of-options", base, "--")
	if !ok {
		return nil
	}
	renamedFrom := map[string]string{}
	fields := strings.Split(listed, "\x00")
	for index := 0; index+2 < len(fields); index += 3 {
		renamedFrom[fields[index+2]] = fields[index+1]
	}
	return renamedFrom
}

// movedEntries writes the claimed findings under their current paths, so that a rewritten baseline, which is then
// compared from a later commit, still hides them.
func movedEntries(entries []any, claims []renamedClaim) []any {
	if len(claims) == 0 {
		return entries
	}
	rows := map[string]*jsv.Object{}
	var order []string
	for _, item := range entries {
		entry, ok := item.(*jsv.Object)
		if !ok {
			continue
		}
		name := entryKey(entry).text()
		if rows[name] == nil {
			order = append(order, name)
		}
		rows[name] = entry.Clone()
	}
	for _, claim := range claims {
		from := rows[claim.from.text()]
		if from == nil {
			continue
		}
		count, _ := from.Number("count")
		from.Set("count", count-1)
		name := claim.to.key.text()
		to := rows[name]
		if to == nil {
			to = jsv.NewObject(
				jsv.Member{Key: "ruleId", Value: claim.to.key.ruleID},
				jsv.Member{Key: "file", Value: claim.to.key.file},
				jsv.Member{Key: "fingerprint", Value: claim.to.key.fingerprint},
				jsv.Member{Key: "count", Value: float64(0)},
			)
			rows[name] = to
			order = append(order, name)
		}
		count, _ = to.Number("count")
		to.Set("count", count+1)
		if context := claim.to.context; context != "" && !slices.Contains(recordedContexts(to), context) {
			contexts := append(recordedContexts(to), context)
			slices.SortFunc(contexts, jskit.CompareStrings)
			to.Delete("context")
			to.Set("contexts", jskit.AnyItems(contexts))
		}
	}
	slices.SortFunc(order, jskit.CompareStrings)
	moved := []any{}
	for _, name := range order {
		if count, ok := rows[name].Number("count"); !ok || count > 0 {
			moved = append(moved, rows[name])
		}
	}
	return moved
}
