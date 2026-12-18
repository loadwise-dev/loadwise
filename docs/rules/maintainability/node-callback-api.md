---
id: node-callback-api
title: node-callback-api
description: "A Node.js fs, dns, crypto or zlib API is called with a callback instead of its promise form."
checker: maintainability
group: "What gets checked"
impact: low
fixable: manual
---

## What it flags

A call such as `fs.readFile(path, 'utf8', (err, text) => ...)`, `dns.lookup(host, cb)`, `crypto.randomBytes(16, cb)` or `zlib.gzip(data, cb)` that passes an inline callback to a Node.js API with a promise form. The callee must resolve to the built-in module through an `import`, `import * as`, named import or `require`, so a project function with the same name is not reported. Covered members:

- `fs`: `access`, `appendFile`, `chmod`, `chown`, `copyFile`, `cp`, `lstat`, `mkdir`, `mkdtemp`, `readFile`, `readdir`, `readlink`, `realpath`, `rename`, `rm`, `rmdir`, `stat`, `symlink`, `truncate`, `unlink`, `utimes`, `writeFile`;
- `dns`: `lookup`, `resolve`, `resolve4`, `resolve6`, `resolveCname`, `resolveMx`, `resolveNs`, `resolveSrv`, `resolveTxt`, `reverse`;
- `crypto`: `generateKeyPair`, `pbkdf2`, `randomBytes`, `scrypt`;
- `zlib`: `brotliCompress`, `brotliDecompress`, `deflate`, `deflateRaw`, `gunzip`, `gzip`, `inflate`, `unzip`.

It stays quiet for `fs/promises` and `fs.promises`, sync forms, calls whose result is kept, calls without an inline function as the last argument, callbacks that pass their error to the enclosing function's own callback (such as a custom `lookup` hook for an http agent, which must keep the callback contract), `fs.exists` (reported by [deprecated-node-api](deprecated-node-api.md)) and `child_process.exec`/`execFile`, whose callback is often used to read the output of a failed command.

This rule is hidden by default because it is often wrong without project context that Loadwise cannot see. Show its findings with `--all-findings`, or set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review

Use `node:fs/promises` or `node:dns/promises`, or wrap a crypto or zlib function once with `util.promisify`, then `await` it inside `try`/`catch`:

```ts
import { readFile } from 'node:fs/promises';

const text = await readFile(path, 'utf8');
```

Callers of a callback-style function must change too, so there is no automatic fix.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "node-callback-api": "off" }
}
```
