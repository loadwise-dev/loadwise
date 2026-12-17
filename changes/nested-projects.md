---
section: Changed
---

When the scanned folder has no `tsconfig.json`, `jsconfig.json` or workspace declaration, Loadwise now also scans each sub-folder that has its own `tsconfig.json` or `jsconfig.json`, in addition to the `apps` and `services` folders it already found. Each source belongs to the shallowest such folder, so no file is scanned twice. Test, example, sample, docs, vendor and generated folders do not count as projects. Auto-discovery stops at 32 nested projects; a note on stderr names the ones skipped, which you can scan separately with `-p <folder>`. Scan-cache keys now cover the installs of these nested projects.
