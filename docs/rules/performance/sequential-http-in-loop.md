---
id: sequential-http-in-loop
title: sequential-http-in-loop
description: "Independent HTTP requests are awaited one at a time inside a loop."
checker: performance
group: "Source checks"
impact: high
fixable: inline
---

## What it flags

Independent HTTP requests are awaited one at a time inside a loop.

It recognizes the global `fetch`, axios (the default export and `axios.create()` instances), and calls on a binding imported from got, ky, undici, node-fetch or superagent (`await superagent.get(url)`, `await request.post(url).set(...)`). A loop that pages with a cursor, retries, or leaves after the first response is a deliberate sequence and stays quiet.

It also recognizes requests through typed SuperAgent `agent()` instances. An agent can share cookies between requests, so verify that later requests do not depend on session state established by earlier responses before parallelizing the loop.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "sequential-http-in-loop": "off" }
}
```
