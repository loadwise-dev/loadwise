---
section: Fixed
---

Scans of monorepos whose packages list a sibling package's sources in `include` (for example `"../core/src"`) no longer analyze those shared files again in every including program, which grew a scan with packages times shared files and took over 30 minutes on large workspaces. The config whose own folder holds a file analyzes it and reports it once; the others still load it for types. A file no config's folder holds is still analyzed by every config that lists it.
