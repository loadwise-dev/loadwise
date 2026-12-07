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

A ternary allowlist also clears the value it returns: `ALLOWED.includes(ext) ? ext : 'jpg'`, or the negated form `!ALLOWED.includes(ext) ? 'jpg' : ext`. `includes` and `has` are matched by name. `ALLOWED` must be a non-empty array literal of strings, or `new Set([...])` of one, written inline or held in a `const`. Every entry must be non-empty, not `.`, and free of `/`, `\`, NUL and `..`. The returned branch must repeat the checked expression exactly. The other branch is still traced, so a fallback from request data is reported. So is a list taken from request data, a list with an unsafe entry such as `'../evil'`, or a branch that returns a different expression than the one checked.

The containment check compares paths lexically, including when an immutable local copy reaches the file operation. Filesystem identity also depends on directory entries such as symbolic links. Filesystem-aware evidence for shared writable directories is tracked separately in [issue #683](https://github.com/loadwise-dev/loadwise/issues/683).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "path-traversal": "off" }
}
```
