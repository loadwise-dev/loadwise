package main

import "github.com/loadwise-dev/loadwise/engine/internal/migrationscli"

func runMigrations(args []string) {
	result := migrationscli.Run(migrationscli.Options{Cwd: workingDirectory(), Args: args})
	endCommand([]string{"rel", "migrations"}, args, commandResult{Stdout: result.Stdout, Stderr: result.Stderr, Code: result.Code})
}
