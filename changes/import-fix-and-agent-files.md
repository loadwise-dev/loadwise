---
section: Fixed
---

- A fix that adds an import after `import a from 'a'; // comment` puts it below that line. The comment used to move to the new import, which could move an `eslint-disable-line` to the wrong statement.
- `loadwise agent init` keeps the CRLF line endings of the JSON settings files it updates.
- The editor reads a `.loadwise/dismissed.json` saved with a byte order mark, and `loadwise agent triage --outcomes` accepts the same encodings as `agent verify`.
- `agent triage`, `agent verdicts` and the notes of a fix run replace control characters that come from scanned files before printing them.
