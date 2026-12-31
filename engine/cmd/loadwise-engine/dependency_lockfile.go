package main

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/depslock"
)

// The dependency advisory check finds the lockfile and asks the engine what it pins.
func init() {
	engine.RegisterScanKind(engine.ScanKind{Name: "lockfile", Handler: readLockfile})
}

func readLockfile(_ *engine.KindRun, payload json.RawMessage) (any, error) {
	var request depslock.Request
	if err := json.Unmarshal(payload, &request); err != nil {
		return nil, err
	}
	return depslock.Read(request)
}
