package plan

import "github.com/loadwise-dev/loadwise/engine/internal/protocol"

// Engine runs one planned request in process and returns its replies in order.
type Engine func(request *protocol.Request) ([]*protocol.Reply, error)
