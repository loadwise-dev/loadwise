package engine_test

// -update rewrites the expectations of mismatching cases from the Go engine, for review in the data's diff.

import (
	"bytes"
	"compress/gzip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

// keyShapes are record-cases/write.mjs keyShapes: text a secret scanner would take for a real key.
var keyShapes = regexp.MustCompile(strings.Join([]string{
	`-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----`,
	`(?:sk|rk|pk)_(?:live|test)_[0-9a-zA-Z]{8,}`,
	`whsec_[0-9a-zA-Z]{16,}`,
	`(?:AKIA|ASIA)[0-9A-Z]{16}`,
	`gh[pousr]_[0-9a-zA-Z]{20,}`,
	`github_pat_[0-9a-zA-Z_]{20,}`,
	`glpat-[0-9a-zA-Z_-]{20,}`,
	`npm_[0-9a-zA-Z]{30,}`,
	`xox[abposr]-[0-9a-zA-Z-]{10,}`,
	`https://hooks\.slack\.com/services/[0-9a-zA-Z/]{20,}`,
	`AIza[0-9A-Za-z_-]{35}`,
	`ya29\.[0-9A-Za-z_-]{20,}`,
	`SG\.[0-9A-Za-z_-]{16,}\.[0-9A-Za-z_-]{16,}`,
	`sk-(?:ant-|proj-|svcacct-)?[0-9a-zA-Z_-]{20,}`,
	`SK[0-9a-f]{32}`,
	`AC[0-9a-f]{32}`,
	`eyJ[0-9A-Za-z_-]{10,}\.eyJ[0-9A-Za-z_-]{10,}\.[0-9A-Za-z_-]{10,}`,
	`(?:postgres(?:ql)?|mysql|mongodb(?:\+srv)?|redis|amqp)://[^\s"'\\/:@]+:[^\s"'\\/@]+@`,
}, "|"))

func hideKeys(text string) string {
	return keyShapes.ReplaceAllStringFunc(text, func(key string) string {
		var parts []string
		for len(key) > 4 {
			parts, key = append(parts, key[:4]), key[4:]
		}
		return strings.Join(append(parts, key), splitMarker)
	})
}

func rewriteExpected(t *testing.T, checker string, cases []*recordedCase, rewritten map[string]*outcome) {
	var data bytes.Buffer
	for _, recorded := range cases {
		line := recorded.stored
		if result := rewritten[recorded.Path]; result != nil {
			line = []byte(withExpected(t, recorded, result))
		}
		data.Write(line)
		data.WriteByte('\n')
	}
	var zipped bytes.Buffer
	writer, err := gzip.NewWriterLevel(&zipped, gzip.BestCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write(data.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(replayFolder, checker+".jsonl.gz"), zipped.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("rewrote %d cases of %s.jsonl.gz", len(rewritten), checker)
}

func withExpected(t *testing.T, recorded *recordedCase, result *outcome) string {
	line, err := jsv.Parse(string(recorded.stored))
	if err != nil {
		t.Fatal(err)
	}
	golden := line.(*jsv.Object).Get("golden").(*jsv.Object)
	values := make([]any, len(result.findings))
	for index, finding := range result.findings {
		if values[index], err = jsv.Parse(hideKeys(string(finding))); err != nil {
			t.Fatal(err)
		}
	}
	if recorded.Golden.Kind == "data" && len(values) == 1 {
		golden.Set("result", values[0])
	} else {
		golden.Set("expected", values)
	}
	return jsv.MustStringify(line, 0)
}
