package engine

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

// maxFrameBytes bounds the length a frame header may announce, so a corrupt header fails instead of allocating.
const maxFrameBytes = 1 << 32

// sessionEnd closes the replies of one request in a session. Status is the exit code a one-shot `scan` would have
// ended with, and Message what it would have printed after "loadwise-engine: ".
type sessionEnd struct {
	Kind    string `json:"kind"`
	Status  int    `json:"status"`
	Message string `json:"message,omitempty"`
}

// Serve answers requests one after another until the input ends, so a CLI process starts the engine once. Each request
// is a frame: its length in bytes on a line of its own, then the request JSON. The replies of a request are those of
// Run, followed by an "end" line. A request that fails ends with a non-zero status and the session continues; a frame
// that cannot be read ends the session with an error.
func Serve(input io.Reader, output io.Writer) error {
	reader := bufio.NewReaderSize(input, 1<<20)
	for {
		body, err := readFrame(reader)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		end := sessionEnd{Kind: "end"}
		if err := serveRequest(body, output); err != nil {
			end.Status = 1
			end.Message = err.Error()
		}
		encoded, _ := json.Marshal(end)
		if _, err := output.Write(append(encoded, '\n')); err != nil {
			return err
		}
		// A one-shot scan returns its heap to the system when its process exits; a session does so between requests.
		debug.FreeOSMemory()
	}
}

func serveRequest(body []byte, output io.Writer) error {
	request := &protocol.Request{}
	if err := json.NewDecoder(bytes.NewReader(body)).Decode(request); err != nil {
		return fmt.Errorf("the scan request is not valid JSON: %w", err)
	}
	return Run(request, output)
}

// readFrame returns the next request, or io.EOF when the input ends between frames.
func readFrame(reader *bufio.Reader) ([]byte, error) {
	header, err := reader.ReadString('\n')
	if errors.Is(err, io.EOF) && header == "" {
		return nil, io.EOF
	}
	if err != nil {
		return nil, fmt.Errorf("the session input ended inside a frame header: %v", err)
	}
	length, err := strconv.ParseUint(strings.TrimSpace(header), 10, 64)
	if err != nil || length > maxFrameBytes {
		return nil, fmt.Errorf("the session frame header %q is not a byte length", strings.TrimSpace(header))
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(reader, body); err != nil {
		return nil, fmt.Errorf("the session input ended inside a request of %d bytes: %v", length, err)
	}
	return body, nil
}
