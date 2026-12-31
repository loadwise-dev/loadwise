package finish

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"runtime"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const maxDismissalBytes = 4 * 1024 * 1024
const occurrenceMarker = "\nloadwise-occurrence:"

// UnusedDismissal identifies an unmatched entry by its location in dismissed.json.
type UnusedDismissal struct {
	File   string
	Line   int
	RuleID string
	Target string
}

type savedDismissal struct {
	UnusedDismissal
	lineText   *string
	occurrence string
	used       bool
}

type dismissalKey struct {
	file, rule string
}

// Dismissals is shared by all pillars of a single scan. Editor scans retain raw
// findings so the language server can restore an entry without another scan.
type Dismissals struct {
	Editor        bool
	IsProjectRule func(string) bool
	env           *Env
	root          string
	mu            sync.Mutex
	directories   map[string]bool
	reviewChecked map[string]bool
	entries       map[dismissalKey][]*savedDismissal
	warnings      []string
	count         int
}

func NewDismissals(env *Env, root string) *Dismissals {
	store := &Dismissals{
		env: env, root: env.Resolve(root),
		directories: map[string]bool{}, reviewChecked: map[string]bool{},
		entries: map[dismissalKey][]*savedDismissal{},
	}
	store.LoadDirectory(store.root)
	return store
}

func (d *Dismissals) Count() int {
	if d == nil {
		return 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.count
}

func (d *Dismissals) Warnings() []string {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	warnings := slices.Clone(d.warnings)
	slices.Sort(warnings)
	return slices.Compact(warnings)
}

func (d *Dismissals) Unused() []UnusedDismissal {
	if d == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	var unused []UnusedDismissal
	for _, entries := range d.entries {
		for _, entry := range entries {
			if !entry.used {
				unused = append(unused, entry.UnusedDismissal)
			}
		}
	}
	slices.SortFunc(unused, func(left, right UnusedDismissal) int {
		if left.File != right.File {
			return strings.Compare(left.File, right.File)
		}
		if left.Line != right.Line {
			return left.Line - right.Line
		}
		if left.Target != right.Target {
			return strings.Compare(left.Target, right.Target)
		}
		return strings.Compare(left.RuleID, right.RuleID)
	})
	return unused
}

func (d *Dismissals) key(path string) string {
	if d.env.Path.IsWindows() {
		return jskit.ToLowerCase(path)
	}
	return path
}

// LoadDirectory records a scanned directory even when every finding in it is gone.
func (d *Dismissals) LoadDirectory(directory string) {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.loadDirectory(directory)
}

func (d *Dismissals) loadDirectory(directory string) { d.loadDirectories([]string{directory}) }

// loadDirectories reads the dismissal files of the directories and of those above them, together: a project has
// thousands of directories, and asking the disk about each in turn held up the report.
func (d *Dismissals) loadDirectories(directories []string) {
	var unread []string
	for _, directory := range directories {
		unread = d.markDirectory(unread, directory)
	}
	type dismissalFile struct {
		name    string
		entries []*savedDismissal
		err     error
	}
	read := make([]dismissalFile, len(unread))
	parallel.For(len(unread), runtime.GOMAXPROCS(0), func(index int) {
		name := d.env.Path.Join(unread[index], ".loadwise", "dismissed.json")
		entries, err := d.readDismissals(name, unread[index])
		read[index] = dismissalFile{name, entries, err}
	})
	for _, file := range read {
		if file.err != nil {
			d.warnings = append(d.warnings, fmt.Sprintf("Could not use %s: %v. Ignoring this dismissal file.", file.name, file.err))
			continue
		}
		for _, entry := range file.entries {
			target := dismissalKey{d.key(entry.Target), entry.RuleID}
			d.entries[target] = append(d.entries[target], entry)
		}
	}
}

// markDirectory adds to unread the directory and those above it that were not loaded yet, outermost first.
func (d *Dismissals) markDirectory(unread []string, directory string) []string {
	key := d.key(directory)
	if d.directories[key] {
		return unread
	}
	relative := d.env.RelativePosix(d.root, directory)
	if d.env.Path.IsAbsolute(relative) || system.IsParentRelative(relative) {
		return unread
	}
	if relative != "" {
		unread = d.markDirectory(unread, d.env.Path.Dirname(directory))
	}
	d.directories[key] = true
	return append(unread, directory)
}

// Recording absence as well as content keeps replay correct on creation,
// modification and removal. Bound the read even if the file changes after stat.
func (d *Dismissals) readDismissals(filename, root string) ([]*savedDismissal, error) {
	info, err := observed.Stat(filename)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("expected a regular file")
	}
	tooLarge := errors.New("file exceeds 4 MiB")
	if info.Size() > maxDismissalBytes {
		return nil, tooLarge
	}
	file, err := observed.Open(filename)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	content, err := io.ReadAll(io.LimitReader(file, maxDismissalBytes+1))
	if err != nil {
		return nil, err
	}
	if len(content) > maxDismissalBytes {
		return nil, tooLarge
	}
	content = bytes.TrimPrefix(content, []byte("\uFEFF"))
	if !utf8.Valid(content) || !json.Valid(content) {
		return nil, errors.New("expected valid JSON")
	}
	return d.parseEntries(content, filename, root)
}

func (d *Dismissals) parseEntries(content []byte, filename, root string) ([]*savedDismissal, error) {
	decoder := json.NewDecoder(bytes.NewReader(content))
	if token, err := decoder.Token(); err != nil || token != json.Delim('[') {
		return nil, errors.New("expected an array")
	}
	var entries []*savedDismissal
	line, previous := 1, 0
	for decoder.More() {
		start := int(decoder.InputOffset())
		var item map[string]any
		if err := decoder.Decode(&item); err != nil {
			return nil, errors.New("expected dismissal objects")
		}
		end := int(decoder.InputOffset())
		offset := start + bytes.IndexByte(content[start:end], '{')
		entry := parseSavedDismissal(item)
		if entry == nil || offset < start {
			return nil, fmt.Errorf("invalid dismissal at entry %d", len(entries)+1)
		}
		line += bytes.Count(content[previous:offset], []byte{'\n'})
		previous = offset
		entry.File, entry.Line = filename, line
		entry.Target = d.env.Resolve(root, entry.Target)
		relative := d.env.RelativePosix(root, entry.Target)
		if relative == "" || d.env.Path.IsAbsolute(relative) || system.IsParentRelative(relative) {
			return nil, fmt.Errorf("invalid target on line %d", line)
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func parseSavedDismissal(item map[string]any) *savedDismissal {
	file, _ := item["file"].(string)
	rule, _ := item["ruleId"].(string)
	if file == "" || strings.ContainsRune(file, 0) || rule == "" {
		return nil
	}
	entry := &savedDismissal{UnusedDismissal: UnusedDismissal{Target: file, RuleID: rule}}
	if value, present := item["lineText"]; present {
		text, ok := value.(string)
		if !ok {
			return nil
		}
		if index := strings.LastIndex(text, occurrenceMarker); index >= 0 {
			entry.occurrence = text[index+len(occurrenceMarker):]
			if entry.occurrence == "" {
				return nil
			}
			text = text[:index]
		}
		entry.lineText = &text
	}
	if value, present := item["occurrence"]; present {
		occurrence, ok := value.(string)
		if !ok || occurrence == "" || entry.lineText == nil {
			return nil
		}
		entry.occurrence = occurrence
	}
	return entry
}
