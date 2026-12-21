package polyglot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"
)

// This file is retryLargeGo of lib/maintainability/polyglot-large-go.ts: a Go file over the parser's path size limit is
// rescanned from stdin with SARIF output, which emits only the matched region.

const (
	largeGoMaxInputBytes   = 24 << 20
	largeGoMaxLineBytes    = 16 << 10
	largeGoMaxOutputBytes  = 64 << 20
	largeGoMaxMatchBytes   = 1 << 20
	largeGoResultLimit     = 65535
	largeGoRetryBudget     = 45 * time.Second
	largeGoPackageRuleID   = "go-package-clause"
	largeGoPackageRuleJSON = `{"id":"go-package-clause","language":"Go","severity":"hint","rule":{"kind":"package_clause"},` +
		`"message":"Go package declaration."}`
)

type sarifRegion struct {
	ByteOffset  *float64 `json:"byteOffset"`
	ByteLength  *float64 `json:"byteLength"`
	StartLine   *float64 `json:"startLine"`
	StartColumn *float64 `json:"startColumn"`
	EndLine     *float64 `json:"endLine"`
	EndColumn   *float64 `json:"endColumn"`
	Snippet     *struct {
		Text *string `json:"text"`
	} `json:"snippet"`
}

type sarifResult struct {
	RuleID  *string `json:"ruleId"`
	Message *struct {
		Text *string `json:"text"`
	} `json:"message"`
	Locations []struct {
		PhysicalLocation *struct {
			Region *sarifRegion `json:"region"`
		} `json:"physicalLocation"`
	} `json:"locations"`
}

// retryLargeGo returns the matches of an oversized Go file, or nil where the JavaScript keeps it unparsable.
func (s *scan) retryLargeGo(rules string, filename string) ([]*match, error) {
	s.largeGoOnce.Do(func() { s.largeGoDeadline = time.Now().Add(largeGoRetryBudget) })
	info, err := os.Stat(filename)
	if err != nil || !info.Mode().IsRegular() || info.Size() > largeGoMaxInputBytes || info.Size() == 0 {
		return nil, nil
	}
	source, err := os.ReadFile(filename)
	if err != nil || int64(len(source)) != info.Size() {
		return nil, nil
	}
	if longestLine(source) > largeGoMaxLineBytes {
		return nil, nil
	}
	ctx, cancel := context.WithDeadline(context.Background(), s.largeGoDeadline)
	defer cancel()
	command := exec.CommandContext(ctx, s.binary, "scan", "--config", s.config, "--inline-rules",
		rules+"\n---\n"+largeGoPackageRuleJSON, "--custom-languages", "ignore", "--format=sarif",
		"--max-results=65535", "--inspect=summary", "--stdin")
	command.Stdin = bytes.NewReader(source)
	command.Stderr = io.Discard
	stdout, err := command.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := command.Start(); err != nil {
		return nil, decline("maintainability checks of an oversized Go file: could not start ast-grep")
	}
	output, readErr := io.ReadAll(io.LimitReader(stdout, largeGoMaxOutputBytes+1))
	if len(output) > largeGoMaxOutputBytes {
		_ = command.Process.Kill()
	}
	waitErr := command.Wait()
	if ctx.Err() != nil {
		return nil, decline("maintainability checks of an oversized Go file past the retry time budget (" + filename + ")")
	}
	var exit *exec.ExitError
	if readErr != nil || len(output) > largeGoMaxOutputBytes || errors.As(waitErr, &exit) {
		return nil, nil
	}
	if waitErr != nil {
		return nil, waitErr
	}
	return readGoMatches(output, len(source)), nil
}

func longestLine(source []byte) int {
	longest := 0
	for len(source) > 0 {
		newline := bytes.IndexByte(source, '\n')
		if newline < 0 {
			return max(longest, len(source))
		}
		longest = max(longest, newline)
		source = source[newline+1:]
	}
	return longest
}

func positiveInteger(value *float64) bool {
	return value != nil && *value > 0 && *value == math.Trunc(*value) && *value <= 1<<53-1
}

func readGoMatches(output []byte, sourceBytes int) []*match {
	var report struct {
		Runs []struct {
			Results *[]sarifResult `json:"results"`
		} `json:"runs"`
	}
	if json.Unmarshal(output, &report) != nil || len(report.Runs) != 1 {
		return nil
	}
	results := report.Runs[0].Results
	if results == nil || len(*results) >= largeGoResultLimit {
		return nil
	}
	matches := make([]*match, 0, len(*results))
	textBytes := 0
	evidence := false
	for _, result := range *results {
		if result.RuleID == nil || result.Message == nil || result.Message.Text == nil || len(result.Locations) == 0 ||
			result.Locations[0].PhysicalLocation == nil || result.Locations[0].PhysicalLocation.Region == nil {
			return nil
		}
		region := result.Locations[0].PhysicalLocation.Region
		if region.Snippet == nil || region.Snippet.Text == nil || !positiveInteger(region.StartLine) ||
			!positiveInteger(region.StartColumn) || !positiveInteger(region.EndLine) || !positiveInteger(region.EndColumn) ||
			region.ByteOffset == nil || region.ByteLength == nil || *region.ByteOffset < 0 ||
			*region.ByteOffset != math.Trunc(*region.ByteOffset) {
			return nil
		}
		offset, length := int(*region.ByteOffset), *region.ByteLength
		if length != float64(len(*region.Snippet.Text)) || length > largeGoMaxMatchBytes ||
			offset+int(length) > sourceBytes {
			return nil
		}
		parsed := &match{RuleID: *result.RuleID, Message: *result.Message.Text, File: "STDIN"}
		if parsed.RuleID == "duplicate-body-candidate" {
			parsed.Text = *region.Snippet.Text
		}
		parsed.Range.Start = &position{Line: int(*region.StartLine) - 1, Column: int(*region.StartColumn) - 1}
		parsed.Range.End = &position{Line: int(*region.EndLine) - 1, Column: int(*region.EndColumn) - 1}
		parsed.Range.ByteOffset.Start = offset
		parsed.Range.ByteOffset.End = offset + int(length)
		textBytes += len(parsed.Text)
		evidence = evidence || parsed.RuleID == largeGoPackageRuleID || isSyntaxError(parsed)
		matches = append(matches, parsed)
	}
	if textBytes > largeGoMaxInputBytes || !evidence {
		return nil
	}
	kept := matches[:0]
	for _, parsed := range matches {
		if parsed.RuleID != largeGoPackageRuleID {
			kept = append(kept, parsed)
		}
	}
	return kept
}

// largeGoEarlyLines is the line count above which ast-grep 0.51 skips a file as fileTooLarge, whatever its size in
// bytes; a file with that many line breaks is the only kind worth retrying before the batch reports it.
const largeGoEarlyLines = 200_000

// startEarlyLargeGo starts retryLargeGo for the Go files ast-grep will skip as too large while the batches still run,
// so the single long ast-grep run overlaps the other scans. Results are only used for files reported too large.
func (s *scan) startEarlyLargeGo(rules string, files []string) {
	slots := make(chan struct{}, max(1, min(runtime.GOMAXPROCS(0), 6)))
	for _, file := range files {
		filename := filepath.Join(s.request.Root, file)
		info, err := os.Stat(filename)
		if err != nil || !info.Mode().IsRegular() || info.Size() < largeGoEarlyLines || info.Size() > largeGoMaxInputBytes {
			continue
		}
		content, err := os.ReadFile(filename)
		if err != nil || bytes.Count(content, []byte{'\n'}) < largeGoEarlyLines {
			continue
		}
		if s.largeGoEarly == nil {
			s.largeGoEarly = map[string]*earlyRetry{}
		}
		early := &earlyRetry{done: make(chan struct{})}
		s.largeGoEarly[file] = early
		go func() {
			slots <- struct{}{}
			defer func() { <-slots; close(early.done) }()
			matches, err := s.retryLargeGo(rules, filename)
			early.result = retryResult{matches: matches, err: err}
		}()
	}
}

// largeGoRetry returns the early result of a file when one was started, else runs the retry now.
func (s *scan) largeGoRetry(rules string, file string) retryResult {
	if early := s.largeGoEarly[file]; early != nil {
		<-early.done
		return early.result
	}
	matches, err := s.retryLargeGo(rules, filepath.Join(s.request.Root, file))
	return retryResult{matches: matches, err: err}
}
