package main

import (
	"errors"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

func TestEvidenceShortReadsUseExportSize(t *testing.T) {
	const source = `"café"`
	reader := iotest.OneByteReader(strings.NewReader(source))
	content, err := readEvidenceBytes(reader, int64(len(source)), "Trace")
	if err != nil || string(content) != source || cap(content) > len(source)+1 {
		t.Fatalf("read %q with capacity %d, error %v", content, cap(content), err)
	}
}

func TestEvidenceUsesActualSizeAfterStat(t *testing.T) {
	const source = `{"rows":123}`
	for _, reportedSize := range []int64{0, 4096} {
		content, err := readEvidenceBytes(strings.NewReader(source), reportedSize, "Plan")
		if err != nil || string(content) != source {
			t.Errorf("stat size %d: read %q, error %v", reportedSize, content, err)
		}
	}
}

func TestEvidenceDescriptorFailureIsNotUsageError(t *testing.T) {
	failure := errors.New("unexpected descriptor read failure")
	content, err := readEvidenceBytes(iotest.ErrReader(failure), 2, "Plan")
	var usage *lwconfig.Error
	if content != nil || err == nil || err.Error() != failure.Error() || errors.As(err, &usage) && usage.Usage {
		t.Fatalf("unexpected descriptor result %q, error %v", content, err)
	}
}
