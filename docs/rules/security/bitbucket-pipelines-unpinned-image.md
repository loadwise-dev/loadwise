---
id: bitbucket-pipelines-unpinned-image
title: bitbucket-pipelines-unpinned-image
description: "A Bitbucket Pipelines build image has no version tag or uses :latest."
checker: security
group: "Rules"
impact: low
fixable: manual
---

## What it flags

An `image:` (a string or `name:`) at the top level or in a `step:` of `bitbucket-pipelines.yml` that has no tag or uses `:latest`. An image with no tag resolves to `:latest`, and both move to new content whenever the publisher pushes, so a later pipeline can run different code with the same secrets and deploy credentials. A version tag still moves for patch releases; a digest (`@sha256:...`) is fully reproducible. Not flagged: images with any other tag, a digest, or a variable (`$CI_REGISTRY_IMAGE`). Pipe versions and `definitions.services` images are not checked.

```yaml
image: node:22.11-alpine
```

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "bitbucket-pipelines-unpinned-image": "off" }
}
```
