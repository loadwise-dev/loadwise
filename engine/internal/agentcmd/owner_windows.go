package agentcmd

import "io/fs"

// Node has no process.getuid on Windows, so ownership is not checked there.
func ownedAndClosed(fs.FileInfo) bool { return true }
