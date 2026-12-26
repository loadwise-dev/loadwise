package polyglot

import (
	"runtime"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/parallel"
)

// generatedHeader is one answer of hasGeneratedHeader.
type generatedHeader struct {
	generated bool
	err       error
}

// hasGeneratedHeader reads a file's header once per scan: its findings, its repeated bodies and its parameter lists all
// ask.
func (s *scan) hasGeneratedHeader(absolute string, nested bool) (bool, error) {
	read, _ := s.headers.LoadOrStore(absolute, sync.OnceValue(func() generatedHeader {
		generated, err := hasGeneratedHeader(absolute, nested)
		return generatedHeader{generated, err}
	}))
	header := read.(func() generatedHeader)()
	return header.generated, header.err
}

// readHeaders reads the headers recordBatch asks for, several at once: batches are recorded one file after the other, and
// opening each of thousands of files takes longer than recording them. A failure waits for the file that asks.
func (s *scan) readHeaders(language *language, output *batchOutput) {
	var files []string
	for _, file := range output.fileOrder {
		if _, skipped := output.unverified[file]; !skipped && asksForHeader(output, file) {
			files = append(files, file)
		}
	}
	parallel.For(len(files), runtime.GOMAXPROCS(0), func(index int) {
		_, _ = s.isGenerated(language, files[index])
	})
}

// asksForHeader reports a file with a finding or a body that may repeat another, before any retry of the file.
func asksForHeader(output *batchOutput, file string) bool {
	if _, retried := output.retriedByFile[file]; retried {
		return false
	}
	for _, parsed := range output.matchesByFile[file] {
		if isCompatibilityMatch(parsed) || strings.HasPrefix(parsed.RuleID, "python-debugger-") ||
			parsed.RuleID == parameterListID || parsed.RuleID == parameterSlotID {
			continue
		}
		if parsed.RuleID != "duplicate-body-candidate" || parsed.Range.End != nil {
			return true
		}
	}
	return false
}
