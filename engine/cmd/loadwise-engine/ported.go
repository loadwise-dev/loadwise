package main

// portedCommands are the `loadwise` commands that run whole in the engine and are not a scan, by the name the Node
// launcher starts them with (bin/go-check.ts). Each registers itself from its own file and returns its exit code.
var portedCommands = map[string]func(args []string) int{}

func registerCommand(name string, run func(args []string) int) {
	if _, taken := portedCommands[name]; taken {
		panic("two commands are named " + name)
	}
	portedCommands[name] = run
}
