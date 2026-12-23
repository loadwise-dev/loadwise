---
id: a11y-media-autoplay
title: a11y-media-autoplay
description: "A video or audio element plays on its own with sound, so it talks over screen readers."
checker: accessibility
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

A video or audio element plays on its own with sound, so it talks over screen readers.

A `<video>` with no source in the markup that a script fills, such as a camera preview (a `ref`, or an `id` in a file that assigns `srcObject`), is only shown with `--all-findings`.

The same applies when the file requests a camera stream and never mentions audio.

## How to review or fix

Review whether the media needs to start itself. Remove `autoplay`, or add `muted` or visible `controls`.

For static HTML media with usable controls, `loadwise a11y --all-findings --json` can show a review edit that removes only the `autoplay` attribute. Apply after review with `loadwise a11y --fix --only <id>`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-media-autoplay": "off" }
}
```
