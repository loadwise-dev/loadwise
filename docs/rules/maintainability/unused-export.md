---
id: unused-export
title: unused-export
description: "An export that no scanned file imports."
checker: maintainability
group: "What gets checked"
impact: low
fixable: inline
related: [unreferenced-file]
---

## What it flags

An export no scanned file imports. Static and type-only imports, `require()` and literal dynamic imports count as use, including imports from `.vue`, `.svelte` and `.astro` files.

A re-export references its source file even if the forwarded names are unused. In ordinary JavaScript and TypeScript modules, Loadwise traces imports through named re-exports (including aliases) and `export *`, which skips `default`.

In a React Native project, `./name` also counts as a use of `name.ios`, `name.android`, `name.native` and `name.web`. When the nearest package declares `react-native`, this also covers `name.windows` and `name.macos`. An explicit import or re-export of `./name.windows` uses only that variant.

An unshadowed `new Worker(new URL('./worker.ts', import.meta.url))` or `SharedWorker` counts as loading the file.

A namespace import or ordinary `require()` uses the whole module. Direct object destructuring of `require()` uses the named keys unless it includes a rest element, a computed key or `default`. `const { a, b: c } = await import('./m')` uses only `a`, `b` and an exported `then`, which awaiting calls. When that `then` reads `this`, which awaiting binds to the module namespace, the import uses the whole module. A rest element, a computed key or a `default` key uses the whole module.

Deep imports by package name from sibling workspace members count as use of the names they import. When the scanned folder's own config has no `paths`, the aliases of an ancestor `tsconfig.json` or `jsconfig.json` that covers it resolve imports. The default aliases of SvelteKit (`$lib`), Nuxt and WXT (`~`, `@`, `~~`, `@@`) resolve even before the framework has generated its own config.

Entry points are `package.json` `main`, `module`, `bin`, `exports` and script paths (also from a `package.json` above the scanned folder, mapped onto the scanned source), literal Node commands in GitHub Actions job steps, local script references in HTML, `nest-cli.json` entry files, `project.json` commands, `tsconfig` `files`, tests, scripts, configuration, migrations, entities, seeds, route folders (`pages/`, `routes/`, and `app/` in Next, Remix or expo-router projects), local plugins named in an Expo app config and `main`/`index` files at a package root.

When a component file cannot be read, findings are contextual, because its imports are unknown. A non-literal `import()` or `require()` makes findings contextual for the files it can load. That is every file when nothing in the specifier is known, and only the files that fit when part of the path is fixed, as in `./jobs/${name}.js`. An unknown specifier in an example, demo, playground, fixture, test, benchmark or docs folder only reaches its own package and the packages it depends on. In a package with a `nuxt.config`, files in the folders Nuxt imports from by itself (`composables`, `utils`, `server/utils`, `shared/utils`, `shared/types` and literal `imports.dirs`) are contextual too.

An import such as `components/card` that no package declares resolves to the file in a source folder of the same package.

Skipped in `--staged` and `--changed-since` runs, which do not see the whole project. When adopting loadwise on an existing codebase, record the current findings once with `loadwise check --write-baseline` and check with `--baseline`, so only new unused exports are reported.

Unused exports in the `ui` folder that a `components.json` names are only shown with `--all-findings`: component kits such as shadcn/ui generate exports a project may not use yet.

Some exports are read without an import and are only shown with `--all-findings`: the ones Node reads itself, GraphQL documents that a code generator collects, an unnamed default export in a file whose other exports are used, default exports in a folder that a package script hands to a tool, test data, and exports with a comment that says they stay on purpose.

Review each unused export in a mock module separately. An intentional fixture and obsolete test data can live in the same file. A test importing one fixture does not establish that it needs the other exports.

When a leading comment marks the file as generated, use `--all-findings` to inspect its unused exports. Change the generator settings if you want to remove one. A folder named `generated` alone does not establish that the generator owns an export.

## Review fixes

Loadwise offers review edits for certain unused names in a private application when its usage inventory supports the change. The edit can remove a declaration's export modifier or one entry in a local export list while retaining the declaration and other exports. For a type re-export it can also remove the type-only import used solely by that export.

Removing a runtime export requires selecting that edit explicitly. Check external callers, runtime module lookups and test mocks first. Findings with uncertain consumers, public package APIs or ambiguous declarations need manual review.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "unused-export": "off" }
}
```
