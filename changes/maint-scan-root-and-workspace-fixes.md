---
section: Fixed
---

- `stray-console` looks for script-only callers of a file only inside the scanned folder. A `package.json` above the project, such as a stray one in the home folder, no longer makes `loadwise maint` list and read every file under it.
- The `duplicate-implementation` fix is no longer offered when the copies sit in different workspace packages or TypeScript projects, since it would make one package import another package's source by relative path.
- A function body that holds an operator chain thousands of terms long no longer stops the whole maintainability scan with "Maximum call stack size exceeded".
- `unused-dependency` no longer turns itself off when the project holds a PDF, archive, media, WebAssembly, database or other binary file.
- `duplicate-implementation` compares functions whose body holds an anonymous block-bodied callback, such as `items.forEach((item) => { ... })`, instead of skipping them.
- Removing an unused local variable whose initializer is the only reference to a value import, such as `const unused = register;` in TypeScript, is marked for review, since the import and its side effects could be dropped.
- The `deprecated-node-api` fix picks its rewrite from the flagged code instead of the finding's wording.
