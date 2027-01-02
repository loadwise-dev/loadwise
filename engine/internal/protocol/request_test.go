package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestDecodeRequestRejectsMalformedJobPairs(t *testing.T) {
	for _, field := range []string{"workspacePackages", "virtualScripts"} {
		for _, row := range []string{`null`, `[]`, `["path"]`, `["path","value","extra"]`, `[null,"value"]`, `["path",null]`, `["path",1]`} {
			body := fmt.Sprintf(`{"version":%d,"jobs":[{"%s":[["first","valid"],%s]}]}`, Version, field, row)
			if _, err := DecodeRequest(strings.NewReader(body), false); err == nil {
				t.Errorf("accepted %s row %s", field, row)
			}
		}
	}
}

func TestJobPairsKeepWireFormat(t *testing.T) {
	const fields = `"workspacePackages":[["pkg","/src"]],"virtualScripts":[["/empty.ts",""],["/view.ts","const title = \"é\";\n"]]`
	body := fmt.Sprintf(`{"version":%d,"jobs":[{%s},{}]}`, Version, fields)
	request, err := DecodeRequest(strings.NewReader(body), false)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(request.Jobs)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), fields) || strings.Count(string(encoded), `"workspacePackages"`) != 1 ||
		strings.Count(string(encoded), `"virtualScripts"`) != 1 {
		t.Fatalf("unexpected job pair encoding: %s", encoded)
	}
}

func TestDecodeRequest(t *testing.T) {
	for version := OldestVersion; version <= Version; version++ {
		body := fmt.Sprintf("{\"version\":%d}\r\n\t ", version)
		request, err := DecodeRequest(strings.NewReader(body), false)
		if err != nil || request.Version != version {
			t.Fatalf("version %d: got %+v, %v", version, request, err)
		}
	}
	const valid = `{"version":1}`
	for _, body := range []string{"null", "[]", valid + " {}", valid + "\nnull", valid + " junk", valid + "\v", valid + strings.Repeat(" ", 4096) + "x"} {
		if _, err := DecodeRequest(strings.NewReader(body), false); err == nil {
			t.Errorf("accepted invalid input %.40q", body)
		}
	}
}

func TestDecodeRequestStopsAtTerminalAndFrameBoundaries(t *testing.T) {
	const valid = "{\"version\":1}\n"
	readErr := errors.New("read beyond the user's input")
	stillOpen := iotest.ErrReader(readErr)
	input := io.MultiReader(strings.NewReader(valid), stillOpen)
	if _, err := DecodeRequest(input, true); err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeRequest(strings.NewReader(valid+"junk"), true); err == nil {
		t.Error("accepted extra data already buffered from a terminal")
	}
	frame := io.LimitReader(io.MultiReader(strings.NewReader(valid), stillOpen), int64(len(valid)))
	if _, err := DecodeRequest(frame, false); err != nil {
		t.Fatalf("read past the frame: %v", err)
	}
	if _, err := DecodeRequest(io.MultiReader(strings.NewReader(valid), stillOpen), false); !errors.Is(err, readErr) {
		t.Errorf("one-shot input: got %v, want the read error", err)
	}
}
