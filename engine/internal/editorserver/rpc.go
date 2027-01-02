// Package editorserver is `loadwise lsp`: the language server every editor uses. It runs the checkers on each
// workspace folder, publishes their findings as diagnostics, and offers hovers, fixes, dismissals and code lenses
// over the Language Server Protocol.
//
// One goroutine, the loop, owns all of the server's state. Scans, probes and timers run elsewhere and reach that
// state only through it.
package editorserver

import (
	"encoding/json"
	"io"
	"strconv"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/jsonrpc"
)

const (
	serverNotInitialized = -32002
	invalidRequest       = -32600
	methodNotFound       = -32601
	internalError        = -32603
)

// loop runs the posted functions one at a time, in order.
type loop struct {
	mutex   sync.Mutex
	ready   *sync.Cond
	queue   []func()
	stopped bool
}

func newLoop() *loop {
	created := &loop{}
	created.ready = sync.NewCond(&created.mutex)
	return created
}

func (l *loop) post(task func()) {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.queue = append(l.queue, task)
	l.ready.Signal()
}

// do runs task on the loop and waits for it. It must not be called from the loop.
func (l *loop) do(task func()) {
	done := make(chan struct{})
	l.post(func() {
		defer close(done)
		task()
	})
	<-done
}

func (l *loop) stop() {
	l.mutex.Lock()
	defer l.mutex.Unlock()
	l.stopped = true
	l.ready.Signal()
}

func (l *loop) run() {
	for {
		l.mutex.Lock()
		for len(l.queue) == 0 && !l.stopped {
			l.ready.Wait()
		}
		if l.stopped {
			l.mutex.Unlock()
			return
		}
		task := l.queue[0]
		l.queue = l.queue[1:]
		l.mutex.Unlock()
		task()
	}
}

type message struct {
	ID     *json.RawMessage `json:"id"`
	Method string           `json:"method"`
	Params json.RawMessage  `json:"params"`
	Result json.RawMessage  `json:"result"`
	Error  *responseError   `json:"error"`
}

type responseError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (failure *responseError) Error() string { return failure.Message }

type reply func(result json.RawMessage, failure error)

// connection sends messages. Only the loop uses it.
type connection struct {
	writer  *jsonrpc.Writer
	next    int
	pending map[string]reply
}

func newConnection(output io.Writer) *connection {
	return &connection{writer: jsonrpc.NewWriter(output), pending: map[string]reply{}}
}

func (c *connection) send(value map[string]any) error {
	value["jsonrpc"] = "2.0"
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return c.writer.Write(encoded)
}

func (c *connection) notify(method string, params any) error {
	return c.send(map[string]any{"method": method, "params": params})
}

// request sends a request; done runs on the loop with the answer.
func (c *connection) request(method string, params any, done reply) {
	id := c.next
	c.next++
	value := map[string]any{"id": id, "method": method}
	if params != nil {
		value["params"] = params
	}
	c.pending[strconv.Itoa(id)] = done
	if err := c.send(value); err != nil {
		delete(c.pending, strconv.Itoa(id))
		done(nil, err)
	}
}

func (c *connection) answer(id json.RawMessage, result any, failure *responseError) {
	value := map[string]any{"id": id, "result": result}
	if failure != nil {
		value = map[string]any{"id": id, "error": failure}
	}
	// A client that is gone cannot be told.
	_ = c.send(value)
}

func (c *connection) resolve(incoming message) {
	key := string(*incoming.ID)
	done, ok := c.pending[key]
	if !ok {
		return
	}
	delete(c.pending, key)
	if incoming.Error != nil {
		done(nil, incoming.Error)
		return
	}
	done(incoming.Result, nil)
}
