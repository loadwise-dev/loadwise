---
id: lossy-same-file-text-rewrite
title: lossy-same-file-text-rewrite
description: "A caller-selected file is decoded permissively as UTF-8 and overwritten after a text edit."
checker: reliability
group: "Source rules"
impact: high
fixable: manual
---

## What it flags

A synchronous Node filesystem read decodes a caller-selected file as UTF-8. The rule follows an unchanged string path parameter from an exported function or public method of an exported class. It recognizes an explicit UTF-8 read or a buffer decoded with `toString`, followed by `replace` or `replaceAll` and a synchronous write to the same path. Node's permissive decoding can replace invalid UTF-8 with U+FFFD, which changes bytes outside the intended edit. The finding appears with `--all-findings`.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Check the application's input encoding contract. If invalid UTF-8 must be rejected, validate with a fatal decoder before writing and preserve any required byte order mark. If other encodings are supported, decode and encode using the file's known encoding.
