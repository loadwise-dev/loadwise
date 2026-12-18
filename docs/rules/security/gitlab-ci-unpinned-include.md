---
id: gitlab-ci-unpinned-include
title: gitlab-ci-unpinned-include
description: "A GitLab CI include loads another project, a remote URL or a component from a moving branch or version."
checker: security
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

A top-level `include:` that loads pipeline configuration other people can change: a `project:` include with no `ref:` (it follows the default branch) or with `ref: main`, `master` or `HEAD`; a `remote:` URL (or a bare `https://` include) without an `integrity:` hash; and a `component:` at `@~latest`, `@main`, `@master`, `@HEAD` or with no version. The included jobs run with this project's CI/CD variables and tokens. [GitLab docs](https://docs.gitlab.com/ci/yaml/includes/)

Not flagged: `local:` and `template:` includes, a `project:` or `ref:` built from a variable such as `$CI_PROJECT_PATH`, a ref that names a tag or commit, a remote URL that contains a full commit SHA, and components on a released version.

```yaml
include:
  - project: my-group/ci-templates
    ref: 0123456789abcdef0123456789abcdef01234567
    file: /build.yml
```

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "gitlab-ci-unpinned-include": "off" }
}
```
