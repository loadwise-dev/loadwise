---
section: Fixed
---

- An array pattern with a gap, such as `const [, second] = pair`, no longer stops a checker. A damaged Git index that lists a folder inside itself no longer ends the engine.
- Several accessibility findings are now shown only with `--all-findings`, each with its reason: a clickable row whose link, switch or button already does the same, a click that a page-wide shortcut or the highlighted list entry repeats, a button that a script of the page names when it loads, a player that only a live stream feeds, a page whose language is set by the server or by an Electron preload script, and pages of draw.io, Apache Cordova and other tools copied into the project.
- `stray-console`, `deprecated-node-api`, `focused-test-committed`, `large-module` and `long-parameter-list` recognize development servers, test support packages, bundled browser modules, specs that no configured run includes, tables of text and `.replace` callbacks.
- Maintainability findings in marked generated blocks, and in more third-party libraries copied into a project, are shown only with `--all-findings`. A dependency cycle through a generated index is reported at an import you can edit.
- `index-redundant-prefix` leaves out the pair of indexes that one PostgreSQL `CREATE TABLE` makes for a column that is both a primary key and unique.
