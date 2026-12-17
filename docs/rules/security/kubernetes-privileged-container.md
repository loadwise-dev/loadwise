---
id: kubernetes-privileged-container
title: kubernetes-privileged-container
description: "A Kubernetes workload explicitly requests a privileged container."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

Reads Kubernetes YAML as a document tree and reviews explicit boolean `privileged: true` values in regular, init, and ephemeral containers. Recognizes Pods and the built-in apps and batch workload kinds at their supported v1 API versions. Review legitimate infrastructure and node administration uses against the deployment policy. [Pod Security Standards](https://kubernetes.io/docs/concepts/security/pod-security-standards/)

Render supported deployment manifests before scanning when the source uses unresolved Helm templates. Findings are contextual and carry no automatic edit.

If a recognized workload needs rendering or cannot be parsed, the security scan prints a coverage note on stderr for that file. The note does not change the exit code, the security baseline or `sec --fix`. Templates and unparsable YAML for other resources, such as Services, ConfigMaps and Ingresses, are left alone without a note.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` or pass `--ignore kubernetes-privileged-container` to skip its YAML checks. File overrides can re-enable a rule disabled in the configuration. Files remain eligible for other security checks.

```json
{ "rules": { "kubernetes-privileged-container": "off" } }
```
