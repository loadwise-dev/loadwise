---
id: path-traversal
title: path-traversal
description: "Request data controls a filesystem path without a recognized containment check."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A file path built from request data reaches `fs`, `res.sendFile` without `root`, `res.download` or `res.render`. `path.basename` and a containment check clear it. An anchored filename allowlist also clears it when the checker can prove the allowed characters and the validated value reaches the file operation unchanged.

Exact `Map.has(value)` membership can establish a filename allowlist when the map has only portable literal keys and stays local and read-only. The value checked by `has` must be the component used in the path.

Membership in a list of string literals, such as `ALLOWED.includes(name) ? name : 'index'` or `if (!ALLOWED.has(name)) return`, also clears the value. A named list, declared in the same file or imported, counts only when it is a `const` array or built-in `Set` that its own file never modifies. Reading or exporting it is fine: calling a read method such as `includes`, `map`, `join` or `toSorted`, iterating it with `for…of`, spreading it, reading `length`, `size` or an element by number, putting it in a string, or passing it to the built-in `String`, `JSON.stringify` or `Array.from`. In its own file, the check no longer counts once the list is assigned to another name, passed to another function, written through an index or `length`, or used through any other member, such as `push`, `add`, `valueOf`, `constructor` or a computed key, or through `call`, `apply` or `bind`. A change made in a file that imports the list is not detected. A top-level list in a browser script, which other scripts on the page share, does not count either.

The containment check compares paths lexically, including when an immutable local copy reaches the file operation. Filesystem identity also depends on directory entries such as symbolic links. Filesystem-aware evidence for shared writable directories is tracked separately in [issue #683](https://github.com/loadwise-dev/loadwise/issues/683).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "path-traversal": "off" }
}
```
