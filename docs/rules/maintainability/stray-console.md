---
id: stray-console
title: stray-console
description: "A console call in production code bypasses the logger, so its output has no level or structure."
checker: maintainability
group: "What gets checked"
impact: low
fixable: inline
---

## What it flags

The rule recognizes literal bracket access such as `console["warn"](value)` and optional calls such as `console?.warn(value)`. Dynamic method names and locally bound `console` objects are skipped. The suggested edit is withheld when it would remove a comment in the callee or change an optional call.

A `console.*` call in server or Node code, as the execution context classifies it, writes unleveled, unstructured output. Browser and frontend files, CLI scripts (a shebang or `process.argv`), vendored or bundled libraries, stories, playgrounds, `dev-env` folders, docs, examples (also `example-apps` folders) and fixtures, hooks that the electron-builder configuration of the package names, calls under an eslint-disable comment for `no-console`, and a call directly followed by `process.exit` or `throw` are skipped, as are tests, configuration, seeds, migrations, logger implementations, development-only guards, last-resort `uncaughtException` handlers and error boundaries. A `log…` function that only passes on what its caller gives it, adding at most `[tags]` and punctuation, counts as a logger implementation. When the file already has a `logger` (or a Nest `this.logger`), the fix routes the call through it and is marked for review.

When the project lists its dependencies and has no logging library or logger module, `console.error` and `console.warn` are only shown with `--all-findings`, because there is no logger to move them to. A `logger` or `logging` file that exports a logger counts as a logger module in any folder of the package, except test, script, frontend and build output folders. A call without arguments, which prints an empty line, is not flagged.

A `console.error` is also only shown with `--all-findings` when it reports that a function of the same file failed after the file was started directly, as in `if (require.main === module) { main().catch((error) => console.error(error)); }`.

When a function starts with `if (process.env.NODE_ENV === 'production') return` using Node's global `process`, later console findings appear only with `--all-findings`. Loadwise checks nested functions separately.

An unexported Node entry invoked directly by a package build, copy or backup script can print operator progress. A build-only Vite plugin can print from its build hooks. A private helper qualifies when every reference calls it directly from one of those contexts.

Calls are only shown with `--all-findings` when printing is the point of the file or the call: a path that names a mock, stub, end-to-end, smoke, demo, sample, fixture, test harness, developer tool or code generation program (`mock-server`, `billing-e2e`), a program that only build, generate or test scripts of its `package.json` run, a message printed once when a server starts listening, output of a program without exports that asks for input, writes files or runs commands and then ends, and a call that a debug, verbose or development switch turns on. A call that only runs when no logger was given is treated the same way.

A call is shown by default only when the file or its package shows a long-running server or desktop program: a request handler, a server, queue or database package, a logger the file already uses, or an Electron application. Without such a sign the output may be meant for whoever runs the program, so the finding is only shown with `--all-findings`.

A module whose code runs only from CLI or script entrypoints is skipped as a whole. Loadwise follows the imports in the module's package (the nearest `package.json`), skipping test files. Every chain of importers must reach an entrypoint within 5 imports. An entrypoint is a file under a `bin`, `cli`, `command(s)`, `script(s)`, `tool(s)`, `seed(s)`, `seeder(s)`, `migration(s)`, `bench` or `benchmark(s)` folder, a file that starts with a shebang or mentions `process.argv`, or a package tooling entry. Relative imports and the `paths` and `baseUrl` aliases of the package's root `tsconfig.json` are followed.

A module that nothing imports is still reported. So is a module with any importer chain that ends at a file that is not an entrypoint, such as server code. A module whose importers only import each other in a cycle is also reported. An entrypoint-looking file that other code imports, such as a `commands/` handler loaded by an app module, does not count as an entrypoint; its importers are followed instead.

A line comment such as `// oxlint-disable-next-line no-console` exempts console calls on the immediately following line.

## Configuration

`allowedMethods` lists the console methods your project uses intentionally. It defaults to an empty list. Supported names are `log`, `info`, `debug`, `warn`, `error`, `trace`, `dir` and `table`. A matching file override can replace the list. For example, this configuration permits `console.error` and keeps `console.log` reportable.

```json
{
  "rules": { "stray-console": { "level": "warn", "options": { "allowedMethods": ["error"] } } }
}
```
