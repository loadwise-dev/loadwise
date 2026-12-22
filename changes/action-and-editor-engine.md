---
section: Changed
---

- The GitHub Action downloads the engine package for its runner from your npm registry and checks it against the hash pinned at the release. Use `@v0` or a release tag: at another commit whose engine sources differ from the last release, the Action stops and names a tag.
- The editor extension carries the engine for its platform, so its download is larger.
