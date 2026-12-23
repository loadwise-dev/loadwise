package engine

import (
	"bytes"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

type frameProbe struct {
	header      string
	largestRead int
}

func (probe *frameProbe) Read(body []byte) (int, error) {
	probe.largestRead = max(probe.largestRead, len(body))
	if probe.header == "" {
		return 0, io.EOF
	}
	count := copy(body, probe.header)
	probe.header = probe.header[count:]
	return count, nil
}

func TestServeDoesNotTrustAnnouncedSize(t *testing.T) {
	const announced = 8 << 20
	probe := &frameProbe{header: fmt.Sprintf("%d\n{}", announced)}
	var output bytes.Buffer
	err := Serve(probe, &output)
	if err == nil || !strings.Contains(err.Error(), "ended inside a request") || output.Len() != 0 {
		t.Fatalf("truncated request produced %q, %v", output.String(), err)
	}
	if probe.largestRead >= announced/2 {
		t.Fatalf("asked for %d bytes before receiving the body", probe.largestRead)
	}
}

func TestServeDrainsInvalidFrameBeforeLargeValidRequest(t *testing.T) {
	text := strings.Repeat("🍉", 300000)
	input := frame("!"+text) + frame(echoRequest(t, text)) + frame(echoRequest(t, "after"))
	var output bytes.Buffer
	if err := Serve(strings.NewReader(input), &output); err != nil {
		t.Fatal(err)
	}
	replies, ends := sessionRequests(t, output.String())
	if len(ends) != 3 || ends[0].Status != 1 || ends[1].Status != 0 || ends[2].Status != 0 ||
		!strings.Contains(replies[1][1], text) || !strings.Contains(replies[2][1], "after") {
		t.Fatalf("wrong replies after oversized malformed payload, ends = %v", ends)
	}
}

func TestServeFrameLimit(t *testing.T) {
	for _, size := range []uint64{maxFrameBytes, maxFrameBytes + 1} {
		var output bytes.Buffer
		err := Serve(strings.NewReader(fmt.Sprintf("%d\n{}", size)), &output)
		expected := "inside a request"
		if size > maxFrameBytes {
			expected = "not a byte length"
		}
		if err == nil || !strings.Contains(err.Error(), expected) || output.Len() != 0 {
			t.Fatalf("size %d: error %v, output length %d", size, err, output.Len())
		}
	}
}

func TestSyntaxOnlyExcludesMixedScans(t *testing.T) {
	request := &protocol.Request{Scans: []protocol.ScanRequest{{Kind: "syntax"}}}
	if !syntaxOnly(request) {
		t.Fatal("syntax-only request would force a full collection")
	}
	request.Scans = append(request.Scans, protocol.ScanRequest{Kind: "echo"})
	if syntaxOnly(request) {
		t.Fatal("mixed scans must still release their heap")
	}
}
