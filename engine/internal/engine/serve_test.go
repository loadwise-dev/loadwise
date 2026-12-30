package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

func frame(body string) string {
	return fmt.Sprintf("%d\n%s", len(body), body)
}

func echoRequest(t *testing.T, text string) string {
	t.Helper()
	encoded, err := json.Marshal(&protocol.Request{
		Version: protocol.Version,
		Scans:   []protocol.ScanRequest{{Kind: "echo", Payload: json.RawMessage(fmt.Sprintf(`{"text":%q}`, text))}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(encoded)
}

// sessionRequests splits a session's output into the reply lines of each request and the end line that closed it.
func sessionRequests(t *testing.T, output string) (replies [][]string, ends []sessionEnd) {
	t.Helper()
	var current []string
	for line := range strings.SplitSeq(strings.TrimSuffix(output, "\n"), "\n") {
		if strings.HasPrefix(line, `{"kind":"end"`) {
			var end sessionEnd
			if err := json.Unmarshal([]byte(line), &end); err != nil {
				t.Fatalf("%v: %s", err, line)
			}
			replies = append(replies, current)
			ends = append(ends, end)
			current = nil
			continue
		}
		current = append(current, line)
	}
	if len(current) > 0 {
		t.Fatalf("replies after the last end line: %q", current)
	}
	return replies, ends
}

func TestServeAnswersEachFrameLikeRun(t *testing.T) {
	first, second := echoRequest(t, "one"), echoRequest(t, "two")
	var output bytes.Buffer
	if err := Serve(strings.NewReader(frame(first)+frame(second)), &output); err != nil {
		t.Fatal(err)
	}
	replies, ends := sessionRequests(t, output.String())
	if len(replies) != 2 {
		t.Fatalf("%d requests answered, want 2", len(replies))
	}
	for index, text := range []string{"one", "two"} {
		if ends[index] != (sessionEnd{Kind: "end"}) {
			t.Fatalf("request %d end %+v", index, ends[index])
		}
		lines := replies[index]
		if len(lines) != 3 || !strings.Contains(lines[1], `"text":"`+text+`"`) || !strings.HasPrefix(lines[2], `{"kind":"done"`) {
			t.Fatalf("request %d replies %q", index, lines)
		}
	}
}

func TestServeReportsAFailedRequestAndContinues(t *testing.T) {
	newer := fmt.Sprintf(`{"version":%d}`, protocol.Version+1)
	var output bytes.Buffer
	if err := Serve(strings.NewReader(frame("{not json")+frame(newer)+frame(echoRequest(t, "after"))), &output); err != nil {
		t.Fatal(err)
	}
	replies, ends := sessionRequests(t, output.String())
	if len(ends) != 3 {
		t.Fatalf("%d requests answered, want 3", len(ends))
	}
	if ends[0].Status != 1 || !strings.HasPrefix(ends[0].Message, "the scan request is not valid JSON") || len(replies[0]) != 0 {
		t.Fatalf("invalid JSON: %+v %q", ends[0], replies[0])
	}
	if ends[1].Status != 1 || !strings.Contains(ends[1].Message, "rebuild the engine") || len(replies[1]) != 0 {
		t.Fatalf("version mismatch: %+v %q", ends[1], replies[1])
	}
	if ends[2].Status != 0 || len(replies[2]) != 3 {
		t.Fatalf("request after failures: %+v %q", ends[2], replies[2])
	}
}

func TestServeEndsAtEndOfInput(t *testing.T) {
	var output bytes.Buffer
	if err := Serve(strings.NewReader(""), &output); err != nil || output.Len() != 0 {
		t.Fatalf("empty session: %v %q", err, output.String())
	}
}

func TestServeRejectsTrailingDataAndContinues(t *testing.T) {
	request := echoRequest(t, "one")
	input := frame(request+" junk") + frame(request+" "+request) + frame(request+" \t\r\n")
	var output bytes.Buffer
	if err := Serve(strings.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	replies, ends := sessionRequests(t, output.String())
	if len(ends) != 3 {
		t.Fatalf("%d requests answered, want 3", len(ends))
	}
	for index := range 2 {
		if ends[index].Status != 1 || !strings.HasPrefix(ends[index].Message, "the scan request is not valid JSON") || len(replies[index]) != 0 {
			t.Errorf("request %d with trailing data: %+v and %d replies", index, ends[index], len(replies[index]))
		}
	}
	if ends[2].Status != 0 || len(replies[2]) != 3 {
		t.Errorf("request with trailing whitespace: %+v and %d replies", ends[2], len(replies[2]))
	}
}

func TestServeRejectsBrokenFrames(t *testing.T) {
	request := echoRequest(t, "one")
	for name, input := range map[string]string{
		"header without newline":             "12",
		"header not a length":                "twelve\n{}",
		"body cut short":                     "100\n{}",
		"complete JSON in a truncated frame": fmt.Sprintf("%d\n%s", len(request)+1, request),
		"negative length":                    "-1\n{}",
	} {
		t.Run(name, func(t *testing.T) {
			var output bytes.Buffer
			if err := Serve(strings.NewReader(input), &output); err == nil {
				t.Fatalf("no error, output %q", output.String())
			}
			if output.Len() != 0 {
				t.Fatalf("replied before failing: %q", output.String())
			}
		})
	}
}
