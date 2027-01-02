// Go counterpart of parseSync and loadModule of node_modules/libpg-query/wasm/index.js (libpg-query 18.3.0).

// Package pgquery runs the PostgreSQL parser of npm libpg-query: the same WASM bytes Node loads, on wazero, so parse
// trees, error messages and cursor positions equal Node's by construction.
package pgquery

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"

	"github.com/loadwise-dev/loadwise/engine/internal/privatedir"
)

// The WASM of npm libpg-query, copied here by scripts/go-engine/build.mjs after checking its hash against
// engine/libpg-query.pin.json. The directory always holds a README, so the package builds without the copy; the
// parser then fails to load.
//
//go:embed wasm
var wasmFiles embed.FS

const wasmPath = "wasm/libpg-query.wasm"

// SqlError is the SqlError of libpg-query: a parse failure with its details.
type SqlError struct {
	Message string
	// Cursor is the 0-based character offset of the failure (`sqlDetails.cursorPosition`).
	Cursor       int
	FileName     string
	FunctionName string
	// LineNumber is 0 for undefined.
	LineNumber int
}

func (failure *SqlError) Error() string { return failure.Message }

// CursorPosition is `sqlDetails.cursorPosition`.
func (failure *SqlError) CursorPosition() (int, bool) { return failure.Cursor, true }

// instance is one instantiated WASM module (the glue's wasmModule).
type instance struct {
	ctx             context.Context
	module          api.Module
	memory          api.Memory
	malloc          api.Function
	free            api.Function
	parseQueryRaw   api.Function
	freeParseResult api.Function
	invalid         bool
}

// loader compiles the module once per process and pools live instances. libpg_query is single-threaded per instance,
// so each concurrent ParseSync borrows an instance from the pool.
type loader struct {
	once     sync.Once
	err      error
	runtime  wazero.Runtime
	compiled wazero.CompiledModule
	cache    wazero.CompilationCache

	mutex sync.Mutex
	idle  []*instance
	// failures counts invalidated instances, like the glue's `failures`.
	failures int
	loaded   bool
}

var shared loader

var background = context.Background()

// Load compiles the WASM module and starts an instance (loadModule). Later calls return the first result.
func Load() error {
	shared.once.Do(func() {
		shared.err = shared.compile()
		if shared.err == nil {
			inst, err := shared.newInstance()
			if err != nil {
				shared.err = err
				return
			}
			shared.mutex.Lock()
			shared.idle = append(shared.idle, inst)
			shared.loaded = true
			shared.mutex.Unlock()
		}
	})
	return shared.err
}

// cacheFolder is where the compiled native code is kept between runs, nil where there is no compiler or no
// folder that only the user can write in. The code is loaded and run as it is found, so a folder another account
// could have written to is never used (privatedir.Open).
func cacheFolder() *privatedir.Folder {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		return nil
	}
	// As for stored check results: an absolute root stands for the user's Loadwise folder, any other is ignored.
	root := os.Getenv("LOADWISE_SCAN_CACHE_ROOT")
	if !filepath.IsAbs(root) {
		base, err := os.UserCacheDir()
		if err != nil || base == "" {
			return nil
		}
		root = filepath.Join(base, "loadwise")
	}
	folder, err := privatedir.Open(filepath.Join(root, "pgquery-wazero"))
	if err != nil {
		return nil
	}
	return folder
}

// runtimeConfig uses wazero's compiler backed by a persistent disk cache so compiled native code is reused across
// invocations. Without a folder for the cache, it falls back to the interpreter to avoid paying AOT compile cost
// on every process start-up.
func runtimeConfig(folder *privatedir.Folder) (wazero.RuntimeConfig, wazero.CompilationCache) {
	if folder != nil {
		if cache, err := wazero.NewCompilationCacheWithDir(folder.Path); err == nil {
			return wazero.NewRuntimeConfigCompiler().WithCompilationCache(cache), cache
		}
	}
	return wazero.NewRuntimeConfigInterpreter(), nil
}

// IsLoaded says whether Load has succeeded.
func IsLoaded() bool {
	shared.mutex.Lock()
	defer shared.mutex.Unlock()
	return shared.loaded
}

func (state *loader) compile() error {
	bytes, err := wasmFiles.ReadFile(wasmPath)
	if err != nil {
		return errors.New("libpg-query.wasm is not embedded in this engine build (build it with scripts/go-engine/build.mjs)")
	}
	// The folder is held until the compiled code has been read from it or written to it.
	folder := cacheFolder()
	defer folder.Close()
	config, cache := runtimeConfig(folder)
	if err = state.compileWith(config, cache, bytes); err != nil && cache != nil {
		// The disk cache fails the whole compilation when it cannot be read or written: a damaged entry, a full disk,
		// a folder another user owns, or another process holding the entry open on Windows.
		_ = state.runtime.Close(background)
		_ = cache.Close(background)
		err = state.compileWith(wazero.NewRuntimeConfigInterpreter(), nil, bytes)
	}
	return err
}

func (state *loader) compileWith(config wazero.RuntimeConfig, cache wazero.CompilationCache, wasm []byte) error {
	state.cache = cache
	state.runtime = wazero.NewRuntimeWithConfig(background, config)
	err := instantiateHost(background, state.runtime)
	if err == nil {
		state.compiled, err = state.runtime.CompileModule(background, wasm)
	}
	return err
}

// newInstance creates a fresh WASM instance from the compiled module (initRuntime runs the constructors).
func (state *loader) newInstance() (*instance, error) {
	module, err := state.runtime.InstantiateModule(background, state.compiled,
		wazero.NewModuleConfig().WithName("").WithStartFunctions())
	if err != nil {
		return nil, err
	}
	ctx := withInvokeExports(background, module)
	// initRuntime: the constructors run before any call.
	if _, err := module.ExportedFunction(exportCallCtors).Call(ctx); err != nil {
		_ = module.Close(background)
		return nil, err
	}
	return &instance{
		ctx:             ctx,
		module:          module,
		memory:          module.ExportedMemory(exportMemory),
		malloc:          module.ExportedFunction(exportMalloc),
		free:            module.ExportedFunction(exportFree),
		parseQueryRaw:   module.ExportedFunction(exportParseQueryRaw),
		freeParseResult: module.ExportedFunction(exportFreeParseResult),
	}, nil
}

func (state *loader) acquire() (*instance, error) {
	state.mutex.Lock()
	if n := len(state.idle); n > 0 {
		inst := state.idle[n-1]
		state.idle[n-1] = nil
		state.idle = state.idle[:n-1]
		state.mutex.Unlock()
		return inst, nil
	}
	state.mutex.Unlock()
	return state.newInstance()
}

// A fresh parser starts with a 40 MiB heap. Keep a few ordinary instances
// warm without retaining peak concurrency or unusually large migration heaps.
const (
	maxIdleInstances = 4
	maxIdleHeapBytes = 64 << 20
)

func (state *loader) release(inst *instance) {
	state.mutex.Lock()
	if inst.invalid {
		state.failures++
	} else if len(state.idle) < maxIdleInstances && inst.memory.Size() <= maxIdleHeapBytes {
		state.idle = append(state.idle, inst)
		state.mutex.Unlock()
		return
	}
	state.mutex.Unlock()
	_ = inst.module.Close(background)
}

// invalidate marks an instance corrupt so release closes and discards it.
func (inst *instance) invalidate() {
	inst.invalid = true
}

// trapMessages are V8's texts for the WebAssembly traps wazero reports, so a trap fails with the message Node gives.
var trapMessages = map[string]string{
	"unreachable":                   "unreachable",
	"out of bounds memory access":   "memory access out of bounds",
	"integer divide by zero":        "divide by zero",
	"integer overflow":              "divide result unrepresentable",
	"invalid conversion to integer": "float unrepresentable in integer range",
	"invalid table access":          "table index is out of bounds",
	"indirect call type mismatch":   "null function or function signature mismatch",
}

const stackOverflowTrap = "stack overflow"

// callWasm is callWasm of the glue: an exception out of a WASM call leaves the instance corrupt, so it is replaced.
func (inst *instance) callWasm(function api.Function, arguments ...uint64) (uint32, error) {
	results, err := function.Call(inst.ctx, arguments...)
	if err == nil {
		if len(results) == 0 {
			return 0, nil
		}
		return uint32(results[0]), nil
	}
	if exit, ok := errors.AsType[*exitStatus](err); ok {
		wrapped := errors.New("libpg_query terminated (" + exit.Error() + "), most likely out of WASM memory; parse large inputs in smaller pieces")
		inst.invalidate()
		return 0, wrapped
	}
	inst.invalidate()
	if aborted, ok := errors.AsType[*abortError](err); ok {
		return 0, aborted
	}
	cause := errors.Unwrap(err)
	if cause == nil {
		return 0, err
	}
	if cause.Error() == stackOverflowTrap {
		// The host's stack ran out inside the call (Node: RangeError).
		message := "stack depth limit exceeded"
		return 0, &SqlError{Message: message, Cursor: 0}
	}
	if message, ok := trapMessages[cause.Error()]; ok {
		return 0, errors.New(message)
	}
	return 0, cause
}

// outOfMemoryError of the glue.
func (inst *instance) outOfMemoryError() error {
	failure := errors.New("libpg_query ran out of WASM memory (heap limit is WASM_MAXIMUM_MEMORY, 1 GiB); parse large inputs in smaller pieces")
	inst.invalidate()
	return failure
}

// decodeUTF8 is TextDecoder's UTF-8 decoding: each maximal invalid subpart becomes U+FFFD.
func decodeUTF8(text string) string {
	if utf8.ValidString(text) {
		return text
	}
	var builder strings.Builder
	for index := 0; index < len(text); {
		character, width := utf8.DecodeRuneInString(text[index:])
		if character != utf8.RuneError || width > 1 {
			builder.WriteString(text[index : index+width])
			index += width
			continue
		}
		builder.WriteRune(utf8.RuneError)
		index += invalidSubpartLength(text[index:])
	}
	return builder.String()
}

// invalidSubpartLength is the length of the maximal subpart of an ill-formed sequence at the start of text (at least
// one byte), as the WHATWG decoder consumes it.
func invalidSubpartLength(text string) int {
	lead := text[0]
	var needed int
	lower, upper := byte(0x80), byte(0xBF)
	switch {
	case lead >= 0xC2 && lead <= 0xDF:
		needed = 1
	case lead >= 0xE0 && lead <= 0xEF:
		needed = 2
		if lead == 0xE0 {
			lower = 0xA0
		} else if lead == 0xED {
			upper = 0x9F
		}
	case lead >= 0xF0 && lead <= 0xF4:
		needed = 3
		if lead == 0xF0 {
			lower = 0x90
		} else if lead == 0xF4 {
			upper = 0x8F
		}
	default:
		return 1
	}
	length := 1
	for ; length <= needed && length < len(text); length++ {
		if text[length] < lower || text[length] > upper {
			break
		}
		lower, upper = 0x80, 0xBF
	}
	return length
}

func (inst *instance) stringToPtr(query string) (uint32, error) {
	// libpg_query takes a NUL-terminated C string: an embedded NUL would end the
	// parse early and silently drop everything after it.
	if strings.Contains(query, "\x00") {
		return 0, errors.New("Query must not contain a NUL (U+0000) character")
	}
	// Unpaired surrogates (here: ill-formed UTF-8) are written as U+FFFD, the same bytes a Postgres driver sends.
	wellFormed := decodeUTF8(query)
	size := uint64(len(wellFormed) + 1)
	pointer, err := inst.callWasm(inst.malloc, size)
	if err != nil {
		return 0, err
	}
	if pointer == 0 || !inst.memory.WriteString(pointer, wellFormed) || !inst.memory.WriteByte(pointer+uint32(len(wellFormed)), 0) {
		inst.invalidate()
		return 0, errors.New("Failed to allocate memory for query")
	}
	return pointer, nil
}

func readUint32(memory api.Memory, pointer uint32) uint32 {
	value, _ := memory.ReadUint32Le(pointer)
	return value
}

// The lexer reads the rest of a run of operator characters again from every "/*" in it, so a long run of openings takes
// time that grows with its square: 32 seconds for 128 KB. A comment banner opens one comment and no migration comes
// near the limit, which is under a second of lexing.
const maxRereadBytes = 1 << 26

func lexesTooSlowly(query string) bool {
	reread, openings := 0, 0
	for index := 0; index < len(query) && reread <= maxRereadBytes; index++ {
		if strings.IndexByte("~!@#^&|`?+-*/<>=%", query[index]) == -1 {
			openings = 0
			continue
		}
		if strings.HasPrefix(query[index:], "/*") {
			openings++
		}
		reread += openings
	}
	return reread > maxRereadBytes
}

// ParseSync is parseSync of libpg-query's index.js, returning the JSON text of the parse result instead of its
// JSON.parse. Load must have succeeded. Safe for concurrent calls.
func ParseSync(query string) (string, error) {
	if err := Load(); err != nil {
		return "", err
	}
	inst, err := shared.acquire()
	if err != nil {
		return "", err
	}
	defer shared.release(inst)
	return inst.parseSync(query)
}

func (inst *instance) parseSync(query string) (parseTree string, failure error) {
	// Input validation
	if query == "" {
		return "", errors.New("Query cannot be empty")
	}
	if lexesTooSlowly(query) {
		return "", &SqlError{Message: "Too many comment openings in one run of operator characters"}
	}
	queryPointer, err := inst.stringToPtr(query)
	if err != nil {
		return "", err
	}
	resultPointer := uint32(0)
	defer func() {
		if inst.invalid {
			return
		}
		if _, err := inst.callWasm(inst.free, uint64(queryPointer)); err != nil && failure == nil {
			parseTree, failure = "", err
			return
		}
		if resultPointer != 0 {
			if _, err := inst.callWasm(inst.freeParseResult, uint64(resultPointer)); err != nil && failure == nil {
				parseTree, failure = "", err
			}
		}
	}()
	resultPointer, err = inst.callWasm(inst.parseQueryRaw, uint64(queryPointer))
	if err != nil {
		return "", err
	}
	if resultPointer == 0 {
		inst.invalidate()
		return "", errors.New("Failed to parse query: memory allocation failed")
	}
	// Read the PgQueryParseResult struct
	memory := inst.memory
	parseTreePointer := readUint32(memory, resultPointer)
	errorPointer := readUint32(memory, resultPointer+8)
	if errorPointer != 0 {
		// Read PgQueryError struct
		messagePointer := readUint32(memory, errorPointer)
		functionNamePointer := readUint32(memory, errorPointer+4)
		fileNamePointer := readUint32(memory, errorPointer+8)
		lineNumber := int32(readUint32(memory, errorPointer+12))
		cursorPosition := int32(readUint32(memory, errorPointer+16))
		message := "Unknown error"
		if messagePointer != 0 {
			message = readCString(memory, messagePointer)
		}
		if message == "out of memory" {
			return "", inst.outOfMemoryError()
		}
		sqlError := &SqlError{Message: message}
		if functionNamePointer != 0 {
			sqlError.FunctionName = readCString(memory, functionNamePointer)
		}
		if fileNamePointer != 0 {
			sqlError.FileName = readCString(memory, fileNamePointer)
		}
		if lineNumber > 0 {
			sqlError.LineNumber = int(lineNumber)
		}
		// Convert to 0-based
		if cursorPosition > 0 {
			sqlError.Cursor = int(cursorPosition - 1)
		}
		return "", sqlError
	}
	if parseTreePointer == 0 {
		inst.invalidate()
		return "", errors.New("libpg_query returned no parse tree: out of WASM memory (heap limit is WASM_MAXIMUM_MEMORY, 1 GiB); parse large inputs in smaller pieces")
	}
	return readCString(memory, parseTreePointer), nil
}

// Parse is parseSync: the parse result as JSON.parse gives it (objects as map[string]any, arrays as []any, numbers
// as float64).
func Parse(query string) (map[string]any, error) {
	text, err := ParseSync(query)
	if err != nil {
		return nil, err
	}
	var result map[string]any
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		return nil, err
	}
	return result, nil
}
