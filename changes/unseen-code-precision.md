---
section: Changed
---

- Performance, reliability, maintainability and accessibility: findings whose fix would edit a copied library, a generated file or build output are only shown with `--all-findings`. The reason says what shows it. A file counts as one by its header comment, its folder, its release number or the helper code a compiler leaves in it.
- Maintainability: an unreferenced file that a build file, workflow, configuration, template or documented command names is only shown with `--all-findings`. So are files that do their work when something loads them and export nothing, files whose neighbors are all loaded by folder or name, translation files loaded by locale, test files a runner picks up by name, console output in mock, end-to-end, smoke, demo and code generation programs, console output behind a debug or verbose switch, and Node API findings in PhantomJS scripts.
- Reliability: a list element without a key is only shown with `--all-findings` when every use of the array puts each item in its own keyed element.
- Accessibility: fields that ask about somebody else, closed Bootstrap dialogs, pages without any text, pages that only feed tests or show markup samples, stories and design mock-ups, backdrops that only close an overlay, decoy fields, and clicks that a keyboard control nearby repeats are only shown with `--all-findings`.
- Maintainability: unreferenced files, unused exports and console calls are shown by default only when the project shows that they are dead or run in a server. Duplicates with one copy written in the project, duplicates between projects that install separately, and long parameter lists that a base class or framework decides are only shown with `--all-findings`.
- Accessibility: hidden controls, form buttons without a type and fields without autocomplete are shown by default only when the markup shows the problem: the control is on the screen, the default type has an effect, or the field asks for the visitor's own details. The message for a secondary button now says that pressing Enter can activate it.
- Reliability and performance: lists without keys and nested components in JSX that is compiled for a library other than React are only shown with `--all-findings`, and so are nested components that only render on the server.
- Compiled Dart files (`*.dart.js`) are no longer scanned.
