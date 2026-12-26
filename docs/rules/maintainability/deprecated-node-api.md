---
id: deprecated-node-api
title: deprecated-node-api
description: "A deprecated Node.js API is used: new Buffer(), url.parse() or fs.exists()."
checker: maintainability
group: "What gets checked"
impact: medium
fixable: inline
---

## What it flags

`new Buffer()` (use `Buffer.alloc` or `Buffer.from`), `url.parse()` (use `new URL()`) or `fs.exists()` (use `fs.access` or `existsSync`). The `Buffer` fix applies to literal arguments. The reviewable `url.parse` fix requires an unshadowed global `URL`, a single simple HTTP(S) literal, and a direct read of `href`, `protocol`, `host`, `hostname` or `pathname` whose value URL normalization preserves. Other `url.parse` calls are left for a manual change.

`crypto.createCipher()` and `crypto.createDecipher()` were removed in Node.js 22. The recursive options on `fs.rmdir`, `fs.rmdirSync` and `fs.promises.rmdir` were removed in Node.js 25. The rule also reports runtime imports, re-exports, literal dynamic imports and Node `require` calls for the built-ins `punycode` and `domain`, with or without the `node:` prefix. These migrations require manual review. See the [Node.js deprecations reference](https://nodejs.org/api/deprecations.html). PhantomJS and CasperJS scripts have their own `fs` module, so their findings are only shown with `--all-findings`.

## Migrating request paths

If your code uses `url.parse()` to match a router's behavior, check how the router handles `..` segments before switching parsers. For `https://example.org/manual/../guide`, `url.parse(input).pathname` returns `/manual/../guide` while `new URL(input).pathname` returns `/guide`. That difference can change which route matches.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "deprecated-node-api": "off" }
}
```
