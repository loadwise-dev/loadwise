package main

import (
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// currentDirectory is the folder the command runs in, spelled as system.EnteredPath does.
func currentDirectory() (string, error) {
	directory, err := os.Getwd()
	if err != nil {
		return "", err
	}
	return system.EnteredPath(directory), nil
}
