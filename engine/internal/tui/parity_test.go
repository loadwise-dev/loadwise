package tui

// Replays the cases a script recorded from the TypeScript browser. LOADWISE_TUI_PARITY names the recording.

import (
	"bufio"
	"encoding/json"
	"hash/fnv"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

type recordedKey struct {
	Text, Name        string
	Ctrl, Meta, Shift bool
}

type recordedStep struct {
	Input      string
	Events     []recordedKey
	Cols, Rows int
	At         []int
	Batches    uint32
	Hash       uint32
	Frame      string
}

type recordedCase struct {
	Raw, Project   string
	Invalid, Color bool
	Order          uint32
	Lines          []string
	Steps          []recordedStep
	TextCase       []json.RawMessage `json:"textCase"`
	BlockCase      []uint64          `json:"blockCase"`
	KeyCase        []json.RawMessage `json:"keyCase"`
}

func digest(text string) uint32 {
	sum := fnv.New32a()
	_, _ = sum.Write([]byte(text))
	return sum.Sum32()
}

func recordedSnippet(finding *Finding) []string {
	if finding.Line == nil || int(*finding.Line*2)%6 != 2 {
		return nil
	}
	message := []rune{}
	units := 0
	for _, character := range finding.Message {
		size := length(string(character))
		if units+size > 40 {
			break
		}
		units += size
		if character <= 0xFFFF {
			message = append(message, character)
		}
	}
	return []string{"  9 │ before", "▶ 10 │ " + string(message), "  11 │\tafter"}
}

// replayKey is the part of onKeypress that needs no terminal or child process, as the recording script has it.
func replayKey(s *state, event keypress, listHeight int, batches *[]string) *state {
	text, pressed := event.text, event.pressed
	apply := func(act action) *state { return applyAction(s, act, 20, nil) }
	switch {
	case s.confirmUnsafeID != "":
		return apply(action{kind: actionClearConfirm})
	case s.searchActive:
		if act := searchAction(s.query, text, pressed); act.kind != actionNone {
			return apply(act)
		}
		return s
	case pressed.name == "q":
		return s
	case pressed.name == "escape":
		switch {
		case s.helpOpen:
			return apply(action{kind: actionToggleHelp})
		case s.detailOpen:
			closed := *s
			closed.detailOpen = false
			return &closed
		case s.query != "":
			return apply(action{kind: actionClearSearch})
		}
		return s
	}
	act := navigationAction(text, pressed, listHeight)
	if s.helpOpen && act.kind != actionToggleHelp {
		switch {
		case act.kind == actionMove:
			s.helpOffset = max(0, s.helpOffset+act.delta)
		case act.kind == actionTop || pressed.name == "home":
			s.helpOffset = 0
		case act.kind == actionBottom || pressed.name == "end":
			s.helpOffset = lastRow
		}
		return s
	}
	rows := buildVisibleRows(s)
	if act.kind != actionNone {
		return applyAction(s, act, listHeight, rows)
	}
	at, _ := rowAt(rows, s.cursor)
	finding := at.finding
	switch {
	case text == "f" && finding != nil && finding.Fixable && !finding.Fixed:
		if finding.FixSafety == safetyUnsafe {
			return apply(action{kind: actionRequestUnsafeConfirm, text: finding.ID})
		}
		return apply(action{kind: actionMarkFixed, text: finding.CheckerShort, ids: map[string]bool{finding.ID: true}})
	case text == "F":
		for _, batch := range fixBatches(bulkSafeTargets(s, at)) {
			*batches = append(*batches, batch.checker+":"+strings.Join(batch.ids, ","))
			ids := map[string]bool{}
			for _, id := range batch.ids {
				ids[id] = true
			}
			s = applyAction(s, action{kind: actionMarkFixed, text: batch.checker, ids: ids}, 20, nil)
		}
	case text == "y" && finding != nil:
		*batches = append(*batches, "copy:"+formatFindingForClipboard(finding, recordedSnippet(finding)))
	}
	return s
}

func orderLines(report *Report) []string {
	lines := []string{}
	for _, f := range report.Findings {
		lines = append(lines, strings.Join([]string{f.Pillar, f.RuleID, f.ID, f.Location, f.Level, f.FixSafety, f.FixDiff,
			f.AbsPath, f.Recipe}, "\x01"))
	}
	return lines
}

func orderDigest(report *Report) uint32 {
	return digest(strings.Join(orderLines(report), "\x02") + strings.Join(report.Coverage, "\x02"))
}

func replayCase(t *testing.T, number int, item recordedCase, cwd string) bool {
	report, err := ParseReport(item.Raw, item.Project, cwd)
	if item.Invalid || err != nil {
		if item.Invalid != (err != nil) {
			t.Errorf("case %d: invalid=%v, got %v", number, item.Invalid, err)
			return false
		}
		return true
	}
	if got := orderDigest(report); got != item.Order {
		for index, line := range orderLines(report)[:min(len(orderLines(report)), len(item.Lines))] {
			if item.Lines[index] != line {
				t.Logf("line %d: got %q want %q", index, line, item.Lines[index])
				break
			}
		}
		t.Errorf("case %d: report differs", number)
		return false
	}
	paths := nodePath()
	s := newState(paths.Basename(paths.Resolve(cwd, item.Project)), report, "")
	for index, step := range item.Steps {
		decoder := &keyDecoder{}
		events := []keypress{}
		emit := func(event keypress) { events = append(events, event) }
		decoder.feed([]byte(step.Input), emit)
		decoder.expire(emit)
		want := []keypress{}
		for _, event := range step.Events {
			want = append(want, keypress{text: event.Text, pressed: key{event.Name, event.Ctrl, event.Meta, event.Shift}})
		}
		// readline waits for the rest of a sequence that ends in Escape; the recording has no timeout.
		if !strings.HasSuffix(step.Input, "\x1b") && !slices.Equal(events, want) {
			t.Errorf("case %d step %d: keys of %q: %+v, want %+v", number, index, step.Input, events, want)
			return false
		}
		batches := []string{}
		for _, event := range want {
			if !canRenderFrame(step.Cols, step.Rows) {
				continue
			}
			visible := buildVisibleRows(s)
			detail := !s.helpOpen && s.detailOpen && findingAt(visible, s.cursor) != nil
			height, _ := layoutHeights(step.Rows, detail)
			s = replayKey(s, event, height, &batches)
		}
		if s.confirmUnsafeID != "" && !canRenderFrame(step.Cols, step.Rows) {
			s = applyAction(s, action{kind: actionClearConfirm}, 20, nil)
		}
		visible := buildVisibleRows(s)
		frame := renderFrame(s, visible,
			frameOptions{cols: step.Cols, rows: step.Rows, color: item.Color, snippet: recordedSnippet})
		offset := s.helpOffset
		if offset == lastRow {
			offset = 1<<53 - 1
		}
		at := []int{s.cursor, s.scrollTop, s.detailScroll, offset, len(visible)}
		if digest(frame) != step.Hash || !slices.Equal(at, step.At) || digest(strings.Join(batches, "|")) != step.Batches {
			detail := ""
			if step.Frame != "" {
				got, expected := strings.Split(frame, "\n"), strings.Split(step.Frame, "\n")
				for line := range max(len(got), len(expected)) {
					if line >= len(got) || line >= len(expected) || got[line] != expected[line] {
						detail = "line " + strconv.Itoa(line) + ": got " + strconv.Quote(lineAt(got, line)) + " want " +
							strconv.Quote(lineAt(expected, line))
						break
					}
				}
			}
			t.Errorf("case %d step %d (%q %dx%d): at %v want %v; batches equal %v; %s", number, index, step.Input,
				step.Cols, step.Rows, at, step.At, digest(strings.Join(batches, "|")) == step.Batches, detail)
			return false
		}
	}
	return true
}

func lineAt(lines []string, index int) string {
	if index < len(lines) {
		return lines[index]
	}
	return "<none>"
}

func replayText(t *testing.T, fields []json.RawMessage) bool {
	var value, fitted, tail, padded, sanitized string
	var width, cells int
	var wrapped, hard []string
	for index, target := range []any{&value, &width, &cells, &fitted, &tail, &padded, &wrapped, &hard, &sanitized} {
		if err := json.Unmarshal(fields[index], target); err != nil {
			t.Fatal(err)
		}
	}
	checks := []struct {
		name      string
		got, want any
		same      bool
	}{
		{"cellWidth", cellWidth(value), cells, cellWidth(value) == cells},
		{"fit", fit(value, width), fitted, fit(value, width) == fitted},
		{"fitTail", fitTail(value, width), tail, fitTail(value, width) == tail},
		{"padRight", padRight(value, width), padded, padRight(value, width) == padded},
		{"wrapLine", wrapLine(value, width, true), wrapped, slices.Equal(wrapLine(value, width, true), wrapped)},
		{"wrapHard", wrapLine(value, width, false), hard, slices.Equal(wrapLine(value, width, false), hard)},
		{"sanitize", sanitize(value), sanitized, sanitize(value) == sanitized},
	}
	for _, check := range checks {
		if !check.same {
			t.Errorf("%s(%q, %d) = %q, want %q", check.name, value, width, check.got, check.want)
			return false
		}
	}
	return true
}

func blockDigest(block rune) uint32 {
	around := [][2]string{{"a", ""}, {"", "a"}, {"😀\u200d", ""}, {"", "\ufe0f"}, {"क\u094d", ""}, {"", "\u20e3"}}
	widths := []string{}
	for point := block; point < block+256; point++ {
		if point >= 0xD800 && point < 0xE000 {
			continue
		}
		var cells strings.Builder
		for _, pair := range around {
			cells.WriteString(strconv.Itoa(cellWidth(pair[0] + string(point) + pair[1])))
		}
		widths = append(widths, cells.String())
	}
	return digest(strings.Join(widths, ","))
}

func replayKeys(t *testing.T, fields []json.RawMessage) bool {
	var input string
	var want []recordedKey
	if err := json.Unmarshal(fields[0], &input); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(fields[1], &want); err != nil {
		t.Fatal(err)
	}
	got := []recordedKey{}
	(&keyDecoder{}).feed([]byte(input), func(event keypress) {
		pressed := event.pressed
		got = append(got, recordedKey{event.text, pressed.name, pressed.ctrl, pressed.meta, pressed.shift})
	})
	if !slices.Equal(got, want) {
		t.Errorf("keys of %q: %+v, want %+v", input, got, want)
		return false
	}
	return true
}

func TestMatchesTypeScriptRecording(t *testing.T) {
	name := os.Getenv("LOADWISE_TUI_PARITY")
	if name == "" {
		t.Skip("LOADWISE_TUI_PARITY names no recording")
	}
	cwd, err := os.Getwd()
	if recorded := os.Getenv("LOADWISE_TUI_PARITY_CWD"); recorded != "" {
		cwd = recorded
	}
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	reader := bufio.NewReaderSize(file, 1<<20)
	cases, frames, texts, blocks, keys, failures := 0, 0, 0, 0, 0, 0
	for failures < 12 {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			break
		}
		var item recordedCase
		if err := json.Unmarshal(line, &item); err != nil {
			t.Fatal(err)
		}
		ok := true
		switch {
		case item.TextCase != nil:
			texts++
			ok = replayText(t, item.TextCase)
		case item.BlockCase != nil:
			blocks++
			if uint64(blockDigest(rune(item.BlockCase[0]))) != item.BlockCase[1] {
				t.Errorf("widths differ in block U+%04X", item.BlockCase[0])
				ok = false
			}
		case item.KeyCase != nil:
			keys++
			ok = replayKeys(t, item.KeyCase)
		default:
			cases++
			frames += len(item.Steps)
			ok = replayCase(t, cases, item, cwd)
		}
		if !ok {
			failures++
		}
	}
	t.Logf("%d states, %d frames, %d texts, %d blocks, %d inputs", cases, frames, texts, blocks, keys)
}
