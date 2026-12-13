---
section: Added
---

`loadwise editor setup` recognizes the launchers of Trae, Qoder, Kiro, Positron and VS Code Insiders (`--editor trae|qoder|kiro|positron|code-insiders`), accepts `--editor grok-build` for Grok Build (the renamed Cursor), and detects Android Studio and the 64-bit JetBrains launcher names. Launcher discovery and the version query were checked against installed Trae and Qoder on Windows; the VSIX installation itself was not run in any of these editors, and the Kiro, Positron and VS Code Insiders launcher names come from vendor documentation and are unverified. Qoder needs a build based on VS Code 1.101 or later. The editor guide also covers coc.nvim, Emacs lsp-mode and remote hosts.
