---
section: Fixed
---

`command-injection` now counts every argument after `cmd /c` and PowerShell `-Command` (any case or prefix, such as `-c`), reads `require('execa').$` and `const` aliases of `$` as templates, and recognises `const spawn = require('cross-spawn').spawn`. `zip-slip-extraction` no longer reports a node-tar options literal that sets both `P` and `preservePaths` unless tar 7 and tar 8.1 both keep paths, and treats a non-literal computed key after the option as unknown. `vm-sandbox-escape` now reports safe-eval, notevil and static-eval called with `new`, `.call` or `.apply`, through element access, or loaded with `await import(...)`, and follows static-eval parser input through stable `let` and `var` locals and destructuring.
