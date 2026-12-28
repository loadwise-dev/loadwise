---
section: Fixed
---

- Automatic fixes that add an import or `require` line now put it after the comment on the preceding line, such as `import a from 'a'; // comment`. The comment used to move to the new line, which could move a directive such as `// eslint-disable-line` to the wrong statement.
- `loadwise agent init` keeps the CRLF line endings of the JSON settings files it updates.
- The editor reads a `.loadwise/dismissed.json` saved with a byte order mark, and `loadwise agent triage --outcomes` accepts the same encodings as `agent verify`.
- `agent triage`, `agent verdicts` and the notes of a fix run replace control characters that come from scanned files before printing them.
