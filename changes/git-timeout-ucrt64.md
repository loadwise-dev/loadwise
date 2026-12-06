---
section: Fixed
---

On Windows, a git command that times out now also stops the shell and tools it started when Git for Windows is installed in its `ucrt64` layout, as recent x64 releases are. Before, only processes under `ucrt64` were treated as part of the installation, so `sh.exe` and `sleep.exe` from `usr\bin` kept running.
