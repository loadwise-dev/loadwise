package agentcmd

// `loadwise agent mcp`: a read-only MCP server over stdin and stdout.

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"

	"github.com/loadwise-dev/loadwise/engine/internal/agentinit"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/text"
	"github.com/loadwise-dev/loadwise/engine/internal/fixhistory"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// What the engine's command sets before Run; a test sets its own.
var (
	// PackageRoot is the folder of loadwise's package.json.
	PackageRoot func() string
	// SendCrashReport sends the opted-in report of a failed scan and says whether it was taken.
	SendCrashReport = func([]string) bool { return false }
)

const (
	mcpUsage          = "Usage: loadwise agent mcp [directory] [--print-config]"
	nodePathVariable  = "LOADWISE_NODE_PATH"
	maxMCPBatchSize   = 32
	maxMCPLineBytes   = 4 * 1024 * 1024
	mcpReadChunkBytes = 64 * 1024
)

// runMCP answers `loadwise agent mcp <args>`.
func runMCP(args []string, stdout, stderr io.Writer) int {
	directory, output, err := mcpCommand(args)
	switch {
	case err != nil:
		return printFailure(err, isExpected(err), stderr)
	case output != "":
		io.WriteString(stdout, output+"\n")
		return 0
	}
	return serveUntilStopped(newMCPServer(directory, stdout, stderr), os.Stdin, stderr)
}

// signalExitBase plus the signal's number is the exit code of a command a signal stopped.
const signalExitBase = 128

// serveUntilStopped serves until the client leaves or a signal arrives. Either way no scan is left running.
func serveUntilStopped(server *mcpServer, input io.Reader, stderr io.Writer) int {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	// A client that closed its end is a failed write here, not a signal that ends the process mid-scan.
	signal.Ignore(syscall.SIGPIPE)
	defer signal.Stop(signals)
	served := make(chan error, 1)
	go func() { served <- server.serve(input) }()
	select {
	case err := <-served:
		switch {
		case server.writeFailure() != nil:
			// The client is gone, so there is nobody to tell.
			return 1
		case err != nil:
			return printFailure(err, isExpected(err), stderr)
		}
		return 0
	case <-server.broken:
		server.cancelAll()
		server.scans.Wait()
		return 1
	case received := <-signals:
		server.cancelAll()
		server.scans.Wait()
		number, _ := received.(syscall.Signal)
		return signalExitBase + int(number)
	}
}

// mcpCommand is the server's project folder, or what the command prints instead of serving.
func mcpCommand(args []string) (directory, output string, err error) {
	parsed, err := lwconfig.ParseArgs(args, []lwconfig.Option{boolean("print-config", ""), boolean("help", "h")})
	if err != nil {
		return "", "", parseFailure(err)
	}
	if parsed.Booleans["help"] {
		return "", mcpUsage, nil
	}
	if len(parsed.Positionals) > 1 {
		return "", "", usageError(mcpUsage)
	}
	cwd, err := WorkingDirectory()
	if err != nil {
		return "", "", err
	}
	if len(parsed.Positionals) == 1 && parsed.Positionals[0] != "" {
		directory = fixhistory.Resolve(parsed.Positionals[0])
	} else {
		directory = fixhistory.FindProjectRoot(cwd)
	}
	info, err := observed.Stat(directory)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", "", err
	}
	if err != nil || !info.IsDir() {
		return "", "", usageError("Expected a project directory.")
	}
	if parsed.Booleans["print-config"] {
		return "", serverConfig(directory), nil
	}
	return directory, "", nil
}

// serverConfig is mcpServerConfig of agent-integrations.ts.
func serverConfig(directory string) string {
	node := os.Getenv(nodePathVariable)
	if node == "" {
		node, _ = observed.LookPath("node")
	}
	return jsv.MustStringify(agentinit.ServerConfig(node, PackageRoot(), directory), 2)
}

func packageVersion() string {
	var manifest struct {
		Version string `json:"version"`
	}
	content, err := observed.ReadFile(filepath.Join(PackageRoot(), "package.json"))
	if err == nil {
		_ = json.Unmarshal(content, &manifest)
	}
	return manifest.Version
}

// messageLines reads records that end with LF or CR. A record over the limit is reported once as oversized, and its
// other bytes are dropped without being kept.
func messageLines(input io.Reader, message func(line []byte) error, oversized func() error) error {
	var line []byte
	dropping := false
	chunk := make([]byte, mcpReadChunkBytes)
	flush := func() error {
		if dropping || len(line) == 0 {
			return nil
		}
		return message(line)
	}
	accept := func(part []byte) error {
		if dropping {
			return nil
		}
		if len(line)+len(part) > maxMCPLineBytes {
			dropping = true
			line = nil
			return oversized()
		}
		line = append(line, part...)
		return nil
	}
	for {
		count, readError := input.Read(chunk)
		bytes := chunk[:count]
		for len(bytes) > 0 {
			end := indexLineEnd(bytes)
			part := bytes
			if end >= 0 {
				part = bytes[:end]
			}
			if err := accept(part); err != nil {
				return err
			}
			if end < 0 {
				break
			}
			if err := flush(); err != nil {
				return err
			}
			line, dropping = line[:0], false
			bytes = bytes[end+1:]
		}
		if readError != nil {
			if errors.Is(readError, io.EOF) {
				return flush()
			}
			return readError
		}
	}
}

func indexLineEnd(bytes []byte) int {
	for index, value := range bytes {
		if value == '\n' || value == '\r' {
			return index
		}
	}
	return -1
}

// queuedCall is a tool call, or a batch that may hold one, waiting for the calls before it.
type queuedCall struct {
	request     jsv.Value
	initialized bool
	// settled is called once the call has started a scan or is answered.
	settled func()
}

// callQueue runs tool calls one after another, as they share the session's paging state. Adding never blocks, so the
// reader still sees a cancellation while a scan runs.
type callQueue struct {
	mutex  sync.Mutex
	ready  *sync.Cond
	calls  []queuedCall
	closed bool
	// outstanding counts the calls added and not yet answered.
	outstanding int
}

func newCallQueue() *callQueue {
	queue := &callQueue{}
	queue.ready = sync.NewCond(&queue.mutex)
	return queue
}

// add queues a call and reports whether no other was waiting or running.
func (queue *callQueue) add(call queuedCall) (idle bool) {
	queue.mutex.Lock()
	idle = queue.outstanding == 0
	queue.outstanding++
	queue.calls = append(queue.calls, call)
	queue.mutex.Unlock()
	queue.ready.Signal()
	return idle
}

func (queue *callQueue) done() {
	queue.mutex.Lock()
	queue.outstanding--
	queue.mutex.Unlock()
}

func (queue *callQueue) close() {
	queue.mutex.Lock()
	queue.closed = true
	queue.mutex.Unlock()
	queue.ready.Signal()
}

// next is false once the queue is closed and empty.
func (queue *callQueue) next() (queuedCall, bool) {
	queue.mutex.Lock()
	defer queue.mutex.Unlock()
	for len(queue.calls) == 0 && !queue.closed {
		queue.ready.Wait()
	}
	if len(queue.calls) == 0 {
		return queuedCall{}, false
	}
	call := queue.calls[0]
	queue.calls = queue.calls[1:]
	return call, true
}

func (server *mcpServer) write(response any) error {
	server.output.Lock()
	defer server.output.Unlock()
	if server.failure == nil {
		if _, server.failure = io.WriteString(server.stdout, jsv.MustStringify(response, 0)+"\n"); server.failure != nil {
			close(server.broken)
		}
	}
	return server.failure
}

func (server *mcpServer) writeFailure() error {
	server.output.Lock()
	defer server.output.Unlock()
	return server.failure
}

func (server *mcpServer) log(detail string) {
	io.WriteString(server.stderr, system.EscapeWorkflowCommands(text.TerminalSafe("Loadwise MCP tool failed: "+detail+"\n")))
}

// serve answers until the client closes its end.
func (server *mcpServer) serve(input io.Reader) error {
	queue := newCallQueue()
	answered := make(chan struct{})
	go func() {
		defer close(answered)
		for call, more := queue.next(); more; call, more = queue.next() {
			server.settle = call.settled
			server.answer(call.request, call.initialized)
			queue.done()
			call.settled()
		}
	}()
	err := messageLines(input, func(line []byte) error {
		server.receive(system.DecodeUTF8(line), queue)
		return server.writeFailure()
	}, func() error {
		return server.write(rpcError(nil, -32700, "Message exceeds maximum allowed size."))
	})
	if err != nil {
		server.cancelAll()
	}
	queue.close()
	<-answered
	if err != nil {
		return err
	}
	return server.writeFailure()
}

func (server *mcpServer) receive(line string, queue *callQueue) {
	if jskit.Trim(line) == "" {
		return
	}
	request, err := jsv.Parse(line)
	if err != nil {
		server.write(rpcError(nil, -32700, "Invalid JSON."))
		return
	}
	batch, isBatch := request.([]any)
	switch {
	case !isBatch:
		server.registerScan(request)
	case server.protocolIs("2025-03-26") && len(batch) <= maxMCPBatchSize:
		for _, item := range batch {
			server.registerScan(item)
		}
	}
	initialized := server.protocol() != ""
	if record, ok := request.(*jsv.Object); isBatch || ok && record.Get("method") == "tools/call" {
		settled := make(chan struct{})
		// A call with no other before it is answered, or its scan running, before the next message is read, as
		// replies to quick calls come in order.
		if queue.add(queuedCall{request, initialized, sync.OnceFunc(func() { close(settled) })}) {
			<-settled
		}
		return
	}
	server.answer(request, initialized)
}
