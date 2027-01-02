---
section: Fixed
---

After-edit hooks for agents other than Claude Code no longer read `CLAUDE_PROJECT_DIR`, so a session started from a Claude Code terminal checks its own project. Run `npx loadwise agent init` again to update installed hooks.
