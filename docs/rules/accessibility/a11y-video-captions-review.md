---
id: a11y-video-captions-review
title: a11y-video-captions-review
description: "A native video with controls has no visible evidence of captions."
checker: accessibility
group: "Rules"
impact: low
fixable: manual
---

## What it flags

Static HTML shows a video with controls and a media source but no captions or subtitles track. A source can be on the video or a child `<source>` element. Chapters, descriptions and metadata tracks do not supply captions. This contextual finding asks for a review because source alone cannot determine whether the media contains speech or embedded captions.

## How to review or fix

Review the media with its intended audience in mind. Provide captions when needed and verify they represent spoken words and meaningful sounds.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "a11y-video-captions-review": "off" }
}
```
