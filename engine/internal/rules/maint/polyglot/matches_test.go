package polyglot

import (
	"context"
	"os"
	"strings"
	"testing"
)

func readAll(stream string) ([]*match, error) {
	var matches []*match
	err := readMatches(strings.NewReader(stream), func(parsed *match) error {
		matches = append(matches, parsed)
		return nil
	})
	return matches, err
}

func TestReadMatchesDecodesOnlyWhatItNeeds(t *testing.T) {
	line := `{"text":"a\"{\\","range":{"byteOffset":{"start":3,"end":9},"start":{"line":1,"column":2},"end":{"line":4,"column":5}},` +
		`"file":"caf\u00e9.go","lines":"\\\\","charCount":{"leading":0},"metaVariables":{"single":{"A":{"text":"}]\""}},"multi":[[]]},` +
		`"language":"Go","ruleId":"r","message":"m \ud83d\ude00","note":null}`
	padded := `{"lines":"` + strings.Repeat("x", 3<<20) + `",` + line[1:]
	matches, err := readAll("warning: {not a match}\n\n" + line + "\r\n" + padded + "\n  " + line)
	if err != nil || len(matches) != 3 {
		t.Fatalf("got %d matches, %v", len(matches), err)
	}
	for _, got := range matches {
		if got.Text != `a"{\` || got.File != "café.go" || got.Language != "Go" || got.RuleID != "r" || got.Message != "m 😀" ||
			*got.Range.Start != (position{1, 2}) || *got.Range.End != (position{4, 5}) ||
			got.Range.ByteOffset.Start != 3 || got.Range.ByteOffset.End != 9 {
			t.Errorf("got %+v", got)
		}
	}
}

func TestReadMatchesRejectsBrokenLines(t *testing.T) {
	complete := `{"text":"a","range":{"start":{"line":1,"column":2}},"file":"a.go","ruleId":"example"}`
	for end := 1; end < len(complete); end++ {
		if _, err := readAll(complete[:end]); err == nil {
			t.Errorf("accepted %s", complete[:end])
		}
	}
	for _, line := range []string{
		`{}`, `{"range":{}}`, `{"text":1,"range":{"start":{}}}`, complete + "x", `{"text" "a"}`, `{,}`, `{"text":}`,
		strings.Replace(complete, `,"ruleId":"example"`, "", 1),
		strings.Replace(complete, `,"file":"a.go"`, "", 1),
		strings.Replace(complete, `"line":1`, `"line":-1`, 1),
		strings.Replace(complete, `"column":2`, `"column":-2`, 1),
		strings.Replace(complete, `"line":1,`, "", 1),
		strings.Replace(complete, `"column":2`, `"column":null`, 1),
		strings.Replace(complete, `"example"}`, `"example",}`, 1),
	} {
		if _, err := readAll(line); err == nil {
			t.Errorf("accepted %s", line)
		}
	}
}

// Processes nothing waits for any more must end with the scan.
func TestCanceledScanStartsNoProcess(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s := &scan{ctx: ctx, binary: os.Args[0], request: Request{Root: t.TempDir()}}
	_, err := s.runBatch(&language{Parser: "go"}, []string{"-test.run=^$"}, []string{"a.go"})
	if err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Fatalf("a canceled scan ran on: %v", err)
	}
}
