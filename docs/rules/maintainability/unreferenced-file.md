---
id: unreferenced-file
title: unreferenced-file
description: "A source file that nothing imports and that is not an entry point."
checker: maintainability
group: "What gets checked"
impact: low
fixable: manual
related: [unused-export]
---

## What it flags

A source file nothing imports that is not an entry point. Static, type-only, `require()`, literal dynamic imports, `export … from` and `export *` count as use, also when a `.vue`, `.svelte` or `.astro` file imports the module.

In a React Native project, `./name` also counts as a use of `name.ios`, `name.android`, `name.native` and `name.web`. When the nearest package declares `react-native`, this also covers `name.windows` and `name.macos`. An explicit import or re-export of `./name.windows` uses only that variant. When `moduleSuffixes` resolves `./name` to a variant, `name` itself still counts as used.

An unshadowed `new Worker(new URL('./worker.ts', import.meta.url))` or `SharedWorker` counts as loading the file. Loadwise also recognizes model files loaded by `sequelize.import()`.

A namespace import or ordinary `require()` uses the whole module. Direct object destructuring of `require()` uses the named keys unless it includes a rest element, a computed key or `default`.

Deep imports by package name from sibling workspace members count as use of the names they import. When the scanned folder's own config has no `paths`, the aliases of an ancestor `tsconfig.json` or `jsconfig.json` that covers it resolve imports. The default aliases of SvelteKit (`$lib`), Nuxt and WXT (`~`, `@`, `~~`, `@@`) resolve even before the framework has generated its own config.

Entry points are `package.json` `main`, `module`, `bin`, `exports` and script paths (also from a `package.json` above the scanned folder, mapped onto the scanned source), literal Node commands in GitHub Actions job steps, local script references in HTML, `nest-cli.json` entry files, `project.json` commands, `tsconfig` `files`, tests, scripts, configuration, migrations, entities, seeds, route folders (`pages/`, `routes/`, and `app/` in Next, Remix or expo-router projects), local plugins named in an Expo app config and `main`/`index` files at a package root.

When a component file cannot be read, findings are contextual, because its imports are unknown. A non-literal `import()` or `require()` makes findings contextual for the files it can load. That is every file when nothing in the specifier is known, and only the files that fit when part of the path is fixed, as in `./jobs/${name}.js`. An unknown specifier in an example, demo, playground, fixture, test, benchmark or docs folder only reaches its own package and the packages it depends on. In a package with a `nuxt.config`, files in the folders Nuxt imports from by itself (`composables`, `utils`, `server/utils`, `shared/utils`, `shared/types` and literal `imports.dirs`) are contextual too.

An import such as `components/card` that no package declares resolves to the file in a source folder of the same package.

Skipped in `--staged` and `--changed-since` runs, which do not see the whole project. When adopting loadwise on an existing codebase, record the current findings once with `loadwise check --write-baseline` and check with `--baseline`, so only new unused files are reported.

A file that something other than an import names is only shown with `--all-findings`, and the finding says which line names it: a build file, a workflow, a configuration, a template tag, a worker or script loader, or a command in the documentation. The same goes for a sample file whose name the test beside it puts together, as in `` `${name}.input.ts` ``, and for two or more files of a package whose default export goes to a `define…` function of the same library, because its tool usually finds them by scanning. Comments, mocks, exclusion lists, lockfiles and changelogs do not count. Files in `generated` folders and in hidden folders such as `.github` are treated the same way, because the tool that owns the folder writes or reads them. So are translation files that sit in a folder of files named by locale, and test files that a runner picks up by name or by a pattern in a package script. Scripts in the `testdata` folder of a Go module are as well, and so are the files of a folder that a script gives to `@fastify/autoload`, `express-openapi` or `require-all`.

Three more kinds are only shown with `--all-findings`: a file that exports nothing and does its work when a page, command or tool loads it, a file with a comment that says what loads it, and a file in a place where nearly no file is ever imported, which suggests that something loads them by folder or name.

A missing import alone does not show that a file is dead, so a finding is shown by default only when the file has named exports and nothing suggests that it is loaded some other way. A file is only shown with `--all-findings` when it runs statements besides its declarations, when it has only an unnamed or default export in a folder that something could load as a whole, when a comment says that it passes on exports for other projects, or when an import that Loadwise cannot resolve probably means this file.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "unreferenced-file": "off" }
}
```
