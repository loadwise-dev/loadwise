---
section: Fixed
---

On Windows, a git command that times out no longer leaves a process behind when git was stopped while starting a child: the cleanup now also stops children that have not started running yet, which Windows lists without an executable path.
