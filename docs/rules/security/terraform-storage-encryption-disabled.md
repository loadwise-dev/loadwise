---
id: terraform-storage-encryption-disabled
title: terraform-storage-encryption-disabled
description: "A Terraform resource explicitly turns off encryption at rest."
checker: security
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

An AWS resource in a `.tf` file that sets `encrypted = false`, `storage_encrypted = false` or `at_rest_encryption_enabled = false`, including inside nested blocks such as `root_block_device`, `ebs_block_device` and launch template block device mappings, and `aws_ebs_encryption_by_default` with `enabled = false`. Unencrypted volumes, snapshots and database storage can be read by anyone who obtains a copy of the disk or snapshot, and many compliance programs require encryption at rest.

Only an explicit `false` counts. A missing attribute is not flagged, because the default depends on the resource, the provider version and account-level settings such as EBS encryption by default. Values from variables are not flagged either.

```hcl
resource "aws_ebs_volume" "data" {
  encrypted = true
}
```

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "terraform-storage-encryption-disabled": "off" }
}
```
