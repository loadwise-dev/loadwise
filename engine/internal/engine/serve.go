package engine

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"runtime/debug"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
)

// Bound how much of an invalid frame Serve must drain. The CLI retries
// requests beyond the session limit through the one-shot scan path.
const maxFrameBytes = 256 << 20

var syntaxCacheRelease func()

// RegisterSyntaxCacheRelease lets the syntax handler retire its last compiler
// state when the session ends or switches back to full scans.
func RegisterSyntaxCacheRelease(release func()) {
	scanKindsMutex.Lock()
	defer scanKindsMutex.Unlock()
	syntaxCacheRelease = release
}

func releaseSyntaxCache() {
	scanKindsMutex.Lock()
	release := syntaxCacheRelease
	scanKindsMutex.Unlock()
	if release != nil {
		release()
	}
}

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
	defer releaseSyntaxCache()
	reader := bufio.NewReaderSize(input, 1<<20)
	for {
		body, err := readFrame(reader)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		length := body.N
		request, decodeErr := protocol.DecodeRequest(body, false)
		// Even invalid JSON must consume its entire frame. Never run a request
		// until all announced bytes have arrived.
		if _, err := io.Copy(io.Discard, body); err != nil || body.N != 0 {
			switch {
			case err == nil && body.N == length:
				err = io.EOF
			case err == nil:
				err = io.ErrUnexpectedEOF
			}
			return fmt.Errorf("the session input ended inside a request of %d bytes: %v", length, err)
		}
		end := sessionEnd{Kind: "end"}
		fullScan := decodeErr == nil && !syntaxOnly(request)
		if fullScan {
			releaseSyntaxCache()
		}
		if decodeErr != nil {
			end.Status = 1
			end.Message = fmt.Sprintf("the scan request is not valid JSON: %v", decodeErr)
		} else if err := Run(request, output); err != nil {
			end.Status = 1
			end.Message = err.Error()
		}
		encoded, _ := json.Marshal(end)
		if _, err := output.Write(append(encoded, '\n')); err != nil {
			return err
		}
		if fullScan {
			debug.FreeOSMemory()
		}
	}
}

func syntaxOnly(request *protocol.Request) bool {
	if len(request.Scans) == 0 || len(request.Jobs) != 0 || len(request.Standalone) != 0 {
		return false
	}
	for _, scan := range request.Scans {
		if scan.Kind != "syntax" {
			return false
		}
	}
	return true
}

// The decoder grows with received bytes, never with the declared frame size.
func readFrame(reader *bufio.Reader) (*io.LimitedReader, error) {
	line, err := reader.ReadSlice('\n')
	if errors.Is(err, io.EOF) && len(line) == 0 {
		return nil, io.EOF
	}
	if err != nil {
		return nil, fmt.Errorf("the session input ended inside a frame header: %v", err)
	}
	header := strings.TrimSpace(string(line))
	length, err := strconv.ParseUint(header, 10, 64)
	if err != nil || length > maxFrameBytes {
		return nil, fmt.Errorf("the session frame header %q is not a byte length", header)
	}
	return &io.LimitedReader{R: reader, N: int64(length)}, nil
}
