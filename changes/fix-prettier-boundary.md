---
section: Security
---

- `loadwise fix` only loads a Prettier installed inside the project's Git repository (or the scanned folder outside one), never one from a parent folder, and a Prettier configuration file found above that folder is not run either: when the only configuration lies above the project boundary, the edited lines are left unformatted instead of being formatted with Prettier's defaults.
- With Prettier 2, which runs each configuration file it finds while looking for one, Loadwise looks for the configuration files itself and leaves the edited lines unformatted when any Prettier configuration lies above the project boundary, so that lookup never runs a configuration from outside the project.
