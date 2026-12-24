---
section: Changed
---

- Performance, reliability, maintainability and accessibility: findings whose fix would edit a copied library, a generated page or build output are only shown with `--all-findings`. The reason says what shows it.
- Maintainability: an unreferenced file that a build file, workflow, configuration, template or documented command names is only shown with `--all-findings`. So are translation files loaded by locale, test files a runner picks up by name, console output in mock, end-to-end, smoke, demo and code generation programs, and Node API findings in PhantomJS scripts.
- Reliability: a list element without a key is only shown with `--all-findings` when every use of the array puts each item in its own keyed element.
- Accessibility: fields that ask about somebody else, closed Bootstrap dialogs, pages without any text, pages that only feed tests or show markup samples, and clicks that a keyboard control nearby repeats are only shown with `--all-findings`.
