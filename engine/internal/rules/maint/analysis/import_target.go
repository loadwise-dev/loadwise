// Port of lib/maintainability/unused/import-target.ts.
// What an import names: a scanned project file, something outside the project, or nothing the scan can see.
package analysis

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// nodeBuiltinModules are the names `isBuiltin` of node:module accepts without a `node:` prefix (the runtime's
// builtinModules without the prefixed entries).
var nodeBuiltinModules = namesOf(`_http_agent _http_client _http_common _http_incoming _http_outgoing _http_server _tls_common _tls_wrap assert assert/strict async_hooks buffer child_process cluster console constants crypto dgram diagnostics_channel dns dns/promises domain events fs fs/promises http http2 https inspector inspector/promises module net os path path/posix path/win32 perf_hooks process punycode querystring readline readline/promises repl stream stream/consumers stream/promises stream/web string_decoder sys timers timers/promises tls trace_events tty url util util/types v8 vm wasi worker_threads zlib`)

// nodePrefixOnlyBuiltinModules are the builtins that exist only under the `node:` scheme.
var nodePrefixOnlyBuiltinModules = namesOf(`ffi sea sqlite test test/reporters`)

// namesOf is the set of the space-separated names; the sets are only read.
func namesOf(names string) map[string]bool {
	set := map[string]bool{}
	for name := range strings.FieldsSeq(names) {
		set[name] = true
	}
	return set
}

// isBuiltin is `isBuiltin` of node:module.
func isBuiltin(specifier string) bool {
	if name, prefixed := strings.CutPrefix(specifier, "node:"); prefixed {
		return nodeBuiltinModules[name] || nodePrefixOnlyBuiltinModules[name]
	}
	return nodeBuiltinModules[specifier]
}

// projectSpecifierHead is /^(?:\.|[@~]\/|#)/: not a package name, a path or alias into the project.
func projectSpecifierHead(specifier string) bool {
	return strings.HasPrefix(specifier, ".") || strings.HasPrefix(specifier, "@/") ||
		strings.HasPrefix(specifier, "~/") || strings.HasPrefix(specifier, "#")
}

// ImportTarget is what an import specifier names.
type ImportTarget struct {
	// Resolved is the scanned project file the import names; "" when undefined.
	Resolved string
	// External is a Node built-in, or a file in an installed package.
	External bool
	// IsMissing means nothing the scan can see backs the import, so usage of the project files it means may be missing.
	IsMissing bool
}

// ResolveImportTarget resolves specifier (the text of literal, a string-literal-like node) from containingFile.
func ResolveImportTarget(resolve model.SpecifierResolver, specifier string, containingFile string, literal *ast.Node) ImportTarget {
	external := isBuiltin(specifier)
	existingProjectTarget := false
	resolved, _ := resolve(specifier, containingFile, literal, func(location model.UnscannedLocation) {
		// Bare package names may still need the workspace resolver to locate their source.
		existingProjectTarget = location == model.UnscannedLocationProject || projectSpecifierHead(specifier)
		external = external || location == model.UnscannedLocationPackage
	})
	isMissing := resolved == "" && !existingProjectTarget
	return ImportTarget{Resolved: resolved, External: external, IsMissing: isMissing}
}
