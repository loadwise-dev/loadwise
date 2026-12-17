---
id: terraform-storage-bucket-public
title: terraform-storage-bucket-public
description: "A Terraform storage bucket or container grants anonymous public access."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

Storage that anyone on the internet can read, declared with literal values in a `.tf` file:

- `aws_s3_bucket` or `aws_s3_bucket_acl` with the canned ACL `public-read`, `public-read-write` or `authenticated-read` (any AWS account).
- `aws_s3_bucket_public_access_block` or `aws_s3_account_public_access_block` that sets `block_public_acls`, `block_public_policy`, `ignore_public_acls` or `restrict_public_buckets` to `false`. One finding lists every setting turned off.
- `google_storage_bucket_iam_member` or `google_storage_bucket_iam_binding` granting a role to `allUsers` or `allAuthenticatedUsers`, and Google Cloud Storage access controls whose `entity` is one of those.
- `azurerm_storage_container` with `container_access_type` `blob` or `container`.

Public buckets are a common source of data leaks: object listings and files are readable without credentials. A bucket that hosts a public website is a legitimate exception; keep its contents to public assets and dismiss the finding with a reason.

Not flagged: values from variables or interpolated strings, a bucket policy document that grants `"Principal": "*"` (policies are not parsed), and `private` or other non-public ACLs.

```hcl
resource "aws_s3_bucket_public_access_block" "assets" {
  bucket                  = aws_s3_bucket.assets.id
  block_public_acls       = true
  block_public_policy     = true
  ignore_public_acls      = true
  restrict_public_buckets = true
}
```

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "terraform-storage-bucket-public": "off" }
}
```
