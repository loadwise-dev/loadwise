package agentcmd

import (
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// WorkingDirectory is process.cwd() of the Node CLI: the folder as it was entered.
func WorkingDirectory() (string, error) {
	directory, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return system.EnteredPath(directory), nil
}

// sessionEra is which protocol a request speaks, and whether its handshake is done.
type sessionEra struct{ modern, initialized bool }
