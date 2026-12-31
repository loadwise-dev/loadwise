// Go counterpart of the runtime imports of node_modules/libpg-query/wasm/libpg-query.js (the emscripten glue).

package pgquery

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"

	"github.com/tetratelabs/wazero"
	"github.com/tetratelabs/wazero/api"
	"github.com/tetratelabs/wazero/experimental/table"
)

// The emscripten build minifies every import and export name. The maps below are those of `wasmImports` and
// `assignWasmExports` in the package's libpg-query.js (sha256 pinned next to the WASM in engine/libpg-query.pin.json);
// a new libpg-query build needs them regenerated.
const (
	importModule = "a"

	exportCallCtors       = "A" // __wasm_call_ctors
	exportMalloc          = "C" // _malloc
	exportFree            = "E" // _free
	exportParseQueryRaw   = "F" // _wasm_parse_query_raw
	exportFreeParseResult = "G" // _wasm_free_parse_result
	exportSetThrew        = "P" // _setThrew
	exportStackRestore    = "Q" // __emscripten_stack_restore
	exportStackGetCurrent = "R" // _emscripten_stack_get_current
	exportMemory          = "z"
)

// invokeImports are the emscripten `invoke_*` trampolines by minified name: the first letter of the signature is the
// result ('v' none, 'i' i32), each further 'i' one i32 parameter after the table index.
var invokeImports = []struct{ name, signature string }{
	{"a", "ii"},
	{"b", "iii"},
	{"c", "vi"},
	{"d", "viii"},
	{"e", "i"},
	{"f", "v"},
	{"g", "iiii"},
	{"h", "viiii"},
	{"i", "iiiii"},
	{"v", "viiiii"},
	{"w", "viiiiiiiiiiiii"},
	{"x", "vii"},
	{"y", "iiiiii"},
}

const (
	wasmPageSize = 65536
	// getHeapMax of libpg-query.js.
	heapMax = 1073741824
	// The overgrowth cap of _emscripten_resize_heap.
	heapOvergrowCap = 100663296

	errnoBadFileDescriptor = 8
	errnoFault             = 21
	errnoOverflow          = 61
	errnoIllegalSeek       = 70
)

var i32 = api.ValueTypeI32

// errLongjmp signals _emscripten_throw_longjmp (EmscriptenSjLj) to the nearest invoke trampoline.
var errLongjmp = errors.New("emscripten longjmp")

// abortError is the WebAssembly.RuntimeError that abort() throws.
type abortError struct{ message string }

func (failure *abortError) Error() string { return failure.message }

func abort(what string) *abortError {
	return &abortError{message: "Aborted(" + what + "). Build with -sASSERTIONS for more info."}
}

// exitStatus is emscripten's ExitStatus, thrown by exit() and proc_exit().
type exitStatus struct{ status uint32 }

func (failure *exitStatus) Error() string {
	return fmt.Sprintf("Program terminated with exit(%d)", int32(failure.status))
}

func i32Types(count int) []api.ValueType {
	types := make([]api.ValueType, count)
	for index := range types {
		types[index] = i32
	}
	return types
}

type invokeExportsKey struct{}

type invokeExports struct {
	stackGetCurrent api.Function
	stackRestore    api.Function
	setThrew        api.Function
}

// ExportedFunction creates a new call engine. Reuse these three leaf functions
// on calls from the same single-borrower instance, including nested invokes.
func withInvokeExports(ctx context.Context, module api.Module) context.Context {
	return context.WithValue(ctx, invokeExportsKey{}, &invokeExports{
		stackGetCurrent: module.ExportedFunction(exportStackGetCurrent),
		stackRestore:    module.ExportedFunction(exportStackRestore),
		setThrew:        module.ExportedFunction(exportSetThrew),
	})
}

func callExport(ctx context.Context, function api.Function, stack []uint64) {
	if err := function.CallWithStack(ctx, stack); err != nil {
		panic(err)
	}
}

// invoke is an `invoke_*` trampoline of libpg-query.js:
//
//	function invoke_iii(index,a1,a2){var sp=stackSave();try{return getWasmTableEntry(index)(a1,a2)}
//	catch(e){stackRestore(sp);if(!(e instanceof EmscriptenEH))throw e;_setThrew(1,0)}}
func invoke(signature string) (api.GoModuleFunc, []api.ValueType, []api.ValueType) {
	parameterCount := len(signature) - 1
	var results []api.ValueType
	if signature[0] == 'i' {
		results = []api.ValueType{i32}
	}
	parameters := i32Types(parameterCount)
	function := func(ctx context.Context, module api.Module, stack []uint64) {
		target := table.LookupFunction(module, 0, uint32(stack[0]), parameters, results)
		// Drop the table index in place. The import stack always has space
		// for all the target parameters and its optional single result.
		copy(stack, stack[1:])
		exports := ctx.Value(invokeExportsKey{}).(*invokeExports)
		var saved [2]uint64
		callExport(ctx, exports.stackGetCurrent, saved[:1])
		if err := target.CallWithStack(ctx, stack); err != nil {
			callExport(ctx, exports.stackRestore, saved[:1])
			if !errors.Is(err, errLongjmp) {
				panic(err)
			}
			saved[0], saved[1] = 1, 0
			callExport(ctx, exports.setThrew, saved[:])
			if len(results) > 0 {
				// The JS function returns undefined, which the WASM import coerces to 0.
				stack[0] = 0
			}
		}
	}
	return function, append([]api.ValueType{i32}, parameters...), results
}

// readCString is UTF8ToString without a length: the bytes up to the first NUL, decoded as UTF-8.
func readCString(memory api.Memory, pointer uint32) string {
	view, ok := memory.Read(pointer, memory.Size()-pointer)
	if !ok {
		return ""
	}
	if end := bytes.IndexByte(view, 0); end >= 0 {
		view = view[:end]
	}
	return decodeUTF8(string(view))
}

// resizeHeap is _emscripten_resize_heap of libpg-query.js.
func resizeHeap(memory api.Memory, requestedSize uint32) bool {
	oldSize := float64(memory.Size())
	maxHeapSize := float64(heapMax)
	requested := float64(requestedSize)
	if requested > maxHeapSize {
		return false
	}
	for cutDown := 1.0; cutDown <= 4; cutDown *= 2 {
		overGrownHeapSize := oldSize * (1 + .2/cutDown)
		overGrownHeapSize = math.Min(overGrownHeapSize, requested+heapOvergrowCap)
		newSize := math.Min(maxHeapSize, math.Ceil(math.Max(requested, overGrownHeapSize)/wasmPageSize)*wasmPageSize)
		// growMemory: pages=(size-oldHeapSize+65535)/65536|0
		pages := int32((newSize - oldSize + 65535) / wasmPageSize)
		if pages < 0 {
			continue
		}
		if _, ok := memory.Grow(uint32(pages)); ok {
			return true
		}
	}
	return false
}

// iovecTotal is the byte count of an iovec array, what doWritev reports for the TTY streams.
func iovecTotal(memory api.Memory, iov uint32, count uint32) (uint32, uint64) {
	const iovecBytes, lengthOffset = 8, 4
	if uint64(iov)+uint64(count)*iovecBytes > uint64(memory.Size()) {
		return 0, errnoFault
	}
	total := uint32(0)
	for index := uint32(0); index < count; index++ {
		length, ok := memory.ReadUint32Le(iov + index*iovecBytes + lengthOffset)
		if !ok {
			return 0, errnoFault
		}
		if length > math.MaxUint32-total {
			return 0, errnoOverflow
		}
		total += length
	}
	return total, 0
}

// instantiateHost registers the import module "a": the emscripten runtime functions the build calls. Only the
// standard streams exist (the Node glue's TTYs); console output is dropped.
func instantiateHost(ctx context.Context, runtime wazero.Runtime) error {
	builder := runtime.NewHostModuleBuilder(importModule)
	export := func(name string, function api.GoModuleFunc, parameters, results []api.ValueType) {
		builder.NewFunctionBuilder().WithGoModuleFunction(function, parameters, results).Export(name)
	}
	for _, trampoline := range invokeImports {
		function, parameters, results := invoke(trampoline.signature)
		export(trampoline.name, function, parameters, results)
	}
	// k: ___assert_fail
	export("k", func(_ context.Context, module api.Module, stack []uint64) {
		memory := module.Memory()
		filename, function := "unknown filename", "unknown function"
		if stack[1] != 0 {
			filename = readCString(memory, uint32(stack[1]))
		}
		if stack[3] != 0 {
			function = readCString(memory, uint32(stack[3]))
		}
		panic(abort("Assertion failed: " + readCString(memory, uint32(stack[0])) + ", at: " +
			filename + "," + fmt.Sprint(int32(stack[2])) + "," + function))
	}, i32Types(4), nil)
	// u: __abort_js
	export("u", func(context.Context, api.Module, []uint64) { panic(abort("")) }, nil, nil)
	// t: __emscripten_runtime_keepalive_clear
	export("t", func(context.Context, api.Module, []uint64) {}, nil, nil)
	// m: __emscripten_throw_longjmp
	export("m", func(context.Context, api.Module, []uint64) { panic(errLongjmp) }, nil, nil)
	// l: __setitimer_js. The Node timer fires on a later task, never inside a synchronous parse.
	export("l", func(_ context.Context, _ api.Module, stack []uint64) { stack[0] = 0 },
		[]api.ValueType{i32, api.ValueTypeF64}, []api.ValueType{i32})
	// n: _emscripten_resize_heap
	export("n", func(_ context.Context, module api.Module, stack []uint64) {
		if resizeHeap(module.Memory(), uint32(stack[0])) {
			stack[0] = 1
		} else {
			stack[0] = 0
		}
	}, i32Types(1), i32Types(1))
	// j: _exit, s: _proc_exit
	exit := func(_ context.Context, _ api.Module, stack []uint64) { panic(&exitStatus{status: uint32(stack[0])}) }
	export("j", exit, i32Types(1), nil)
	export("s", exit, i32Types(1), nil)
	isStandardStream := func(fd uint64) bool { return uint32(fd) <= 2 }
	// r: _fd_close
	export("r", func(_ context.Context, _ api.Module, stack []uint64) {
		if isStandardStream(stack[0]) {
			stack[0] = 0
		} else {
			stack[0] = errnoBadFileDescriptor
		}
	}, i32Types(1), i32Types(1))
	// o: _fd_read. Standard input is empty.
	export("o", func(_ context.Context, module api.Module, stack []uint64) {
		if !isStandardStream(stack[0]) {
			stack[0] = errnoBadFileDescriptor
			return
		}
		module.Memory().WriteUint32Le(uint32(stack[3]), 0)
		stack[0] = 0
	}, i32Types(4), i32Types(1))
	// p: _fd_seek. The TTYs cannot seek.
	export("p", func(_ context.Context, _ api.Module, stack []uint64) {
		if isStandardStream(stack[0]) {
			stack[0] = errnoIllegalSeek
		} else {
			stack[0] = errnoBadFileDescriptor
		}
	}, []api.ValueType{i32, api.ValueTypeI64, i32, i32}, i32Types(1))
	// q: _fd_write
	export("q", func(_ context.Context, module api.Module, stack []uint64) {
		if !isStandardStream(stack[0]) {
			stack[0] = errnoBadFileDescriptor
			return
		}
		memory := module.Memory()
		total, errno := iovecTotal(memory, uint32(stack[1]), uint32(stack[2]))
		if errno == 0 && !memory.WriteUint32Le(uint32(stack[3]), total) {
			errno = errnoFault
		}
		stack[0] = errno
	}, i32Types(4), i32Types(1))
	_, err := builder.Instantiate(ctx)
	return err
}
