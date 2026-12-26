package plan

import "github.com/loadwise-dev/loadwise/engine/internal/protocol"

// Engine answers one engine request (the JSON text a child would write to the engine) with the replies the engine
// produced, in order: engine.Session.Run in the single-process check. A returned error is what a failed engine
// process would report.
type Engine func(request []byte) ([]*protocol.Reply, error)
