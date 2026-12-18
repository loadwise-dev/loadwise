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

SuperAgent requests through an `agent()` created separately on each iteration can report. A reused or unverified agent stays quiet because it may carry cookies or session state between iterations.

Loadwise traces the collection the loop walks. A small fixed set, such as an array literal, an enum or a list that every caller of a non-exported function fills with a literal, makes the finding contextual. When the loop walks database query rows or request input, the finding carries `confidence: "confirmed"` and names the traced source. A loop over any other or untraced collection, including an HTTP response list, keeps its usual tier.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "sequential-http-in-loop": "off" }
}
```
