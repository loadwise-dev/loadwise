---
section: Changed
---

- A first argument that is neither a command nor an existing directory is reported as `No such project directory: <argument>`, a usage error that crash reporting never sends. When the argument is close to a command, the message adds the suggestion, as in `No such project directory: src. Did you mean the "sec" command?`.
- An unknown `check` option suggests the closest option and points to `loadwise check --help` instead of printing Node's raw parser text.
- `loadwise explain` suggests the nearest rule id for an unknown rule, points to `loadwise explain --list --search <keyword>`, prints the rule's documentation URL, and does not end with an empty line when a rule has no example note.
- `loadwise completion` also prints Zsh and Fish completion scripts. Zsh completion offers checker names after `--only=` and after a comma in a list.
