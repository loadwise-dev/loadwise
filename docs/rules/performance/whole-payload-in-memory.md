---
id: whole-payload-in-memory
title: whole-payload-in-memory
description: "An operation loads an entire file, stream, or response into memory."
checker: performance
group: "Source checks"
impact: medium
fixable: manual
---

## What it flags

A handler reads a request-chosen path with `fs.readFile`, or a download or stream is buffered whole only to be written out.

Downloads covered: a fetch `Response` read with `arrayBuffer()`, `blob()` or `text()`; axios with `responseType: 'arraybuffer'` whose `data` is only written out; got's `.buffer()` and `responseType: 'buffer'` whose `body` is only written out; undici `request` bodies read with `arrayBuffer()`, `blob()`, `bytes()` or `text()`; and ky's `arrayBuffer()`, `blob()`, `bytes()` and `text()`, on the call or on the awaited response, also called with static brackets (`ky(url)['arrayBuffer']()`). A `text()` body counts only when it goes to a file or stream. The axios and got checks follow the response through `(await call).data`, a `const` holding it or a destructured `data`/`body`; a response passed anywhere else stays quiet. ky instances from `ky.create()`/`ky.extend()` and superagent (which buffers through its own parsers) are left out.

## How to review or fix

Stream it with `pipeline`. The `Response` check needs fetch types.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "whole-payload-in-memory": "off" }
}
```
