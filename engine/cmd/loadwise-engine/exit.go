package main

import (
	"os"
	"strconv"
)

// exitNoticeVariable is set by a launcher (bin/go-check.ts) that reads the exit status from the fourth stream it
// opened for this process.
const exitNoticeVariable = "LOADWISE_EXIT_NOTICE"

// exitNotice is the launcher's stream; nil when nobody reads one.
var exitNotice *os.File

// takeExitNotice opens the launcher's stream. The variable is for this process alone, not for what it starts.
func takeExitNotice() {
	if os.Getenv(exitNoticeVariable) != "1" {
		return
	}
	_ = os.Unsetenv(exitNoticeVariable)
	exitNotice = launcherStream()
}

// exit ends the process after its last output. The system takes the memory of a large scan back before anyone sees the
// process end, which holds up the caller for as long as half a second. So the launcher is told the status first, and
// ends while the memory is still being returned.
func exit(code int) {
	if exitNotice != nil {
		// Whoever reads the report sees its end, and the scanned folder can be removed.
		_ = os.Stdout.Close()
		_ = os.Stderr.Close()
		leaveWorkingDirectory()
		_, _ = exitNotice.WriteString(strconv.Itoa(code) + "\n")
	}
	os.Exit(code)
}
