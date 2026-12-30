---
section: Changed
---

Pull requests limited to workflow tests, the CI capacity retry helper or Go tests and replay fixtures run their respective test suites and lint checks without rebuilding the CLI or scan engine. Mixed changes, full CI requests and merge queue runs retain normal coverage.
