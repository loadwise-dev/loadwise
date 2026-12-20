// Port of lib/performance/types/http-call.ts.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

type HttpLibrary string

const (
	HttpLibraryFetch      HttpLibrary = "fetch"
	HttpLibraryAxios      HttpLibrary = "axios"
	HttpLibraryGot        HttpLibrary = "got"
	HttpLibraryUndici     HttpLibrary = "undici"
	HttpLibraryNodeFetch  HttpLibrary = "node-fetch"
	HttpLibrarySuperagent HttpLibrary = "superagent"
	HttpLibraryHTTP       HttpLibrary = "http"
)

// HttpCallDescription is how an outgoing HTTP call is written: which library it uses and where its options and limits
// live.
type HttpCallDescription struct {
	Library HttpLibrary
	// Receiver is the imported or global Identifier the call goes through (`fetch`, `axios`, `got`...).
	Receiver *ast.Node
	// OptionsIndex is which argument holds the options object; -1 when the limit is chained or set on the request.
	OptionsIndex int
	// LimitKeys are the option keys that put a limit on the call.
	LimitKeys []string
	// LimitProperty is the option a fix adds to give the call a limit.
	LimitProperty string
}
