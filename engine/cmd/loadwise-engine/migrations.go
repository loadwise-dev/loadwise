package main

import "github.com/loadwise-dev/loadwise/engine/internal/migrationscli"

func runMigrations(args []string) {
	runWhole([]string{"rel", "migrations"}, args, func() commandResult {
		result := migrationscli.Run(migrationscli.Options{Cwd: workingDirectory(), Args: args})
		return commandResult{Stdout: result.Stdout, Stderr: result.Stderr, Code: result.Code}
	})
}
