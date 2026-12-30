package main

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestEvidenceCommands(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("LOADWISE_CONCURRENCY", "off")
	writeProjectFile(t, ".", "-trace.json", "\uFEFF"+`{"resourceSpans":[]}`)
	writeProjectFile(t, ".", "plan.json", `{"Plan":{"Node Type":"Seq Scan","Actual Rows":2,"Actual Loops":5,"Rows Removed by Filter":198}}`)
	for _, test := range []struct {
		operation string
		args      []string
		want      string
	}{
		{"plan", []string{"-h"}, evidencePlanUsage},
		{"traces", []string{"--help"}, evidenceTracesUsage},
		{"traces", []string{"--report-crashes", "--concurrency=1", "--json", "--", "-trace.json"},
			"{\n  \"scannedSpans\": 0,\n  \"eligibleDbSpans\": 0,\n  \"findings\": []\n}\n"},
	} {
		if got := evidenceCommand(test.operation, test.args); got != (commandResult{Stdout: test.want}) {
			t.Errorf("%s %q: got %+v, want %q", test.operation, test.args, got, test.want)
		}
	}
	plan := evidenceCommand("plan", []string{"plan.json"})
	if plan.Code != 1 || !strings.HasPrefix(plan.Stdout, "Plan [pg-sequential-scan] ") ||
		!strings.HasSuffix(plan.Stdout, `{"node":"Seq Scan","examined":1000,"returned":10,"loops":5}`+"\npostgresql execution plan, 1 finding(s).\n") {
		t.Errorf("unexpected plan: %+v", plan)
	}
}

func TestEvidenceCommandImpact(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("LOADWISE_CONCURRENCY", "off")
	writeProjectFile(t, ".", "trace.json", repeatedTrace)
	trace := evidenceCommand("traces", []string{"trace.json", "--threshold=2"})
	if trace.Code != 1 || !strings.Contains(trace.Stdout, " parent 0200000000000000 [repeated-db-span] ") ||
		!strings.Contains(trace.Stdout, "\n  Impact: ") || strings.Contains(trace.Stdout, "private_table") {
		t.Errorf("unexpected trace: %+v", trace)
	}
}

func TestEvidenceCommandUsageErrors(t *testing.T) {
	directory := t.TempDir()
	t.Chdir(directory)
	missingPath := "missing"
	if runtime.GOOS == "windows" {
		missingPath = filepath.Join(directory, missingPath)
	}
	t.Setenv("LOADWISE_CONCURRENCY", "off")
	writeProjectFile(t, ".", "broken", "{")
	writeProjectFile(t, ".", "binary", "\x00")
	writeProjectFile(t, ".", "utf16", "\xff\xfe{\x00")
	const threshold = "--threshold must be an integer of at least 2."
	for _, test := range []struct {
		command, message string
	}{
		{"plan", "Pass exactly one executed query plan to plan."},
		{"traces a b", "Pass exactly one JSON trace export to traces."},
		{"traces --treshold 2 file", "Unknown option --treshold. Did you mean --threshold? Run loadwise perf traces --help for the options."},
		{"traces file --threshold=1", threshold},
		{"traces file --threshold=+2", threshold},
		{"traces file --threshold=2.0", threshold},
		{"traces file --threshold=9007199254740992", threshold},
		{"plan broken", "Plan file contains invalid JSON."},
		{"traces missing", "ENOENT: no such file or directory, open '" + missingPath + "'"},
		{"traces .", "Trace file is not a regular file. Pass an exported JSON file."},
		{"plan binary", "Plan file is not JSON. Binary OTLP protobuf is not supported; export the data as JSON."},
		{"traces utf16", "Trace file must be UTF-8 encoded JSON."},
	} {
		args := strings.Fields(test.command)
		got := evidenceCommand(args[0], args[1:])
		if got != (commandResult{Code: 2, Stderr: test.message + "\n", Threw: true}) {
			t.Errorf("%q: got %+v, want %s", test.command, got, test.message)
		}
	}
}

func TestEvidenceReadBoundaries(t *testing.T) {
	content, err := readEvidenceBytes(strings.NewReader("export"), 1, "Plan")
	if err != nil || string(content) != "export" {
		t.Errorf("file grew: got %q, %v", content, err)
	}
	if _, err := readEvidenceBytes(nil, maxEvidenceBytes+1, "Trace"); err == nil ||
		!strings.HasPrefix(err.Error(), "Trace file is 128.0 MiB, over the 128.0 MiB limit.") {
		t.Errorf("oversize: got %v", err)
	}
	if binaryEvidence([]byte(strings.Repeat("\x01", binarySniffBytes-1)+"😀")) || !binaryEvidence([]byte("\xff\x02\x03")) {
		t.Error("binary sample misclassified a truncated character or raw bytes")
	}
}
