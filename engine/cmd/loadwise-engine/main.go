// Command loadwise-engine is Loadwise's scan engine. The Node CLI starts it, writes one scan request on stdin and
// reads newline-delimited replies from stdout (internal/protocol).
//
//	loadwise-engine check    run `loadwise check`
//	loadwise-engine cli      run a `loadwise` command line that is a check without saying so
//	loadwise-engine plan     print the engine requests a check would send (for this engine's development)
//	loadwise-engine scan     read a request from stdin, answer on stdout
//	loadwise-engine serve    answer length-framed requests from stdin until it ends (engine.Serve)
//	loadwise-engine hello    print the protocol version, the compiler version and the ported rules
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"

	// Every analyzer and every ported unit registers itself when its package is linked in.
	_ "github.com/loadwise-dev/loadwise/engine/internal/registry"
)

const usageExitCode = 2

func main() {
	copy(os.Args[1:], system.EnteredArguments(os.Args[1:]))
	takeExitNotice()
	command := ""
	if len(os.Args) > 1 {
		command = os.Args[1]
	}
	switch command {
	case "hello":
		if err := rule.Verify(); err != nil {
			fail(err)
		}
		encoded, err := json.Marshal(engine.Hello())
		if err != nil {
			fail(err)
		}
		writeReport(string(encoded) + "\n")
	case "scan":
		avoidPowerThrottling()
		tuneGC(concurrentEngines)
		request, err := protocol.DecodeRequest(os.Stdin, system.IsTerminal(os.Stdin))
		if err != nil {
			fail(fmt.Errorf("the scan request is not valid JSON: %w", err))
		}
		if err := engine.Run(request, os.Stdout); err != nil {
			fail(err)
		}
	case "serve":
		avoidPowerThrottling()
		tuneGC(concurrentEngines)
		if err := engine.Serve(os.Stdin, os.Stdout); err != nil {
			fail(err)
		}
	case "checker":
		runChecker(os.Args[2:])
	case "check":
		runCheck(os.Args[2:])
	case "cli":
		runCommandLine(os.Args[2:])
	case "plan":
		runCheckPlan(os.Args[2:])
	case "migrations":
		runMigrations(os.Args[2:])
	case "contracts":
		runContracts(os.Args[2:])
	case "dockerfile":
		runDockerfile(os.Args[2:])
	case "evidence-plan":
		runEvidence("plan", os.Args[2:])
	case "evidence-traces":
		runEvidence("traces", os.Args[2:])
	case "fixture":
		if err := engine.RunFixtures(os.Stdin, os.Stdout); err != nil {
			fail(err)
		}
	default:
		if run, ported := portedCommands[command]; ported {
			exit(run(os.Args[2:]))
		}
		fmt.Fprintln(os.Stderr, "usage: loadwise-engine scan < request.json | loadwise-engine serve | loadwise-engine hello")
		os.Exit(usageExitCode)
	}
}

// writeStderr prints notes, which quote file names and settings of the scanned project.
func writeStderr(text string) { os.Stderr.WriteString(system.StderrSafe(text)) }

func fail(err error) {
	writeStderr("loadwise-engine: " + err.Error() + "\n")
	os.Exit(1)
}
