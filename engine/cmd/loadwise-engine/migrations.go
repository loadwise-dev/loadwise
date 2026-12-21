package main

import (
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/migrationscli"
)

func runMigrations(args []string) {
	cwd, err := os.Getwd()
	if err != nil {
		fail(err)
	}
	result := migrationscli.Run(migrationscli.Options{
		Cwd:  cwd,
		Args: args,
	})
	if result.Stdout != "" {
		os.Stdout.WriteString(result.Stdout)
	}
	if result.Stderr != "" {
		os.Stderr.WriteString(result.Stderr)
	}
	os.Exit(result.Code)
}
