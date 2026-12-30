package main

import (
	"bytes"
	"io"
	"path/filepath"
	"runtime"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

const (
	mebibyte         = 1 << 20
	maxEvidenceBytes = 128 * mebibyte
	binarySniffBytes = 4096
)

func readEvidence(filename, label string) ([]byte, error) {
	// Node resolves relative paths before opening them on Windows. Keep the same diagnostic.
	if runtime.GOOS == "windows" {
		absolute, err := filepath.Abs(filename)
		if err != nil {
			return nil, checkrun.FileError(err)
		}
		filename = absolute
	}
	file, err := observed.OpenNonBlocking(filename)
	if err != nil {
		return nil, checkrun.FileError(err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, checkrun.FileError(err)
	}
	if !info.Mode().IsRegular() {
		return nil, &lwconfig.Error{Usage: true, Message: label + " file is not a regular file. Pass an exported JSON file."}
	}
	content, err := readEvidenceBytes(file, info.Size(), label)
	if err != nil {
		return nil, err
	}
	if binaryEvidence(content) {
		return nil, &lwconfig.Error{Usage: true, Message: label + " file is not JSON. Binary OTLP protobuf is not supported; export the data as JSON."}
	}
	if !utf8.Valid(content) {
		return nil, &lwconfig.Error{Usage: true, Message: label + " file must be UTF-8 encoded JSON."}
	}
	return content, nil
}

func oversizedEvidence(label string, size int64) error {
	found := ""
	if size > 0 {
		found = " " + jskit.ToFixed(float64(size)/mebibyte, 1) + " MiB,"
	}
	limit := jskit.ToFixed(maxEvidenceBytes/mebibyte, 1)
	return &lwconfig.Error{Usage: true, Message: label + " file is" + found + " over the " + limit +
		" MiB limit. Export a smaller time window and try again."}
}

// Reading one extra byte detects growth after Stat without a second allocation for a stable export.
func readEvidenceBytes(reader io.Reader, size int64, label string) ([]byte, error) {
	if size > maxEvidenceBytes {
		return nil, oversizedEvidence(label, size)
	}
	content := make([]byte, size+1)
	total := 0
	for {
		count, err := io.ReadFull(reader, content[total:])
		total += count
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return content[:total], nil
		}
		if err != nil {
			return nil, checkrun.FileError(err)
		}
		if total > maxEvidenceBytes {
			return nil, oversizedEvidence(label, 0)
		}
		larger := make([]byte, min(maxEvidenceBytes+1, max(mebibyte, total*2)))
		copy(larger, content)
		content = larger
	}
}

// Distinguish raw protobuf from text that needs a different encoding. The sample can end inside a UTF-8 character.
func binaryEvidence(content []byte) bool {
	if bytes.HasPrefix(content, []byte{0xff, 0xfe}) || bytes.HasPrefix(content, []byte{0xfe, 0xff}) {
		return false
	}
	head := content[:min(len(content), binarySniffBytes)]
	if bytes.IndexByte(head, 0) != -1 {
		return true
	}
	if utf8.Valid(head) {
		return false
	}
	if len(content) > len(head) {
		for cut := 1; cut < utf8.UTFMax; cut++ {
			if utf8.Valid(head[:len(head)-cut]) {
				return false
			}
		}
	}
	controls := 0
	for _, value := range head {
		if value == 0x7f || value < 0x20 && value != '\t' && value != '\n' && value != '\r' {
			controls++
		}
	}
	return controls*10 > len(head)
}
