---
section: Changed
---

- Performance, reliability, maintainability and accessibility: findings whose fix would edit a copied library, a generated file or build output are only shown with `--all-findings`. The reason says what shows it. A file counts as one by its header comment, its folder, its release number or the helper code a compiler leaves in it.
- Maintainability: an unreferenced file that a build file, workflow, configuration, template or documented command names is only shown with `--all-findings`. So are files that do their work when something loads them and export nothing, files whose neighbors are all loaded by folder or name, translation files loaded by locale, test files a runner picks up by name, console output in mock, end-to-end, smoke, demo and code generation programs, console output behind a debug or verbose switch, and Node API findings in PhantomJS scripts.
- Reliability: a list element without a key is only shown with `--all-findings` when every use of the array puts each item in its own keyed element.
- Accessibility: fields that ask about somebody else, closed Bootstrap dialogs, pages without any text, pages that only feed tests or show markup samples, stories and design mock-ups, backdrops that only close an overlay, decoy fields, and clicks that a keyboard control nearby repeats are only shown with `--all-findings`.
