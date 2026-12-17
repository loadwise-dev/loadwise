---
id: storage-object-public-acl
title: storage-object-public-acl
description: "A storage call makes a bucket or its objects publicly readable, or turns off a public-access guardrail."
checker: security
group: "Rules"
impact: high
fixable: inline
---

## What it flags

A storage call makes a bucket or its objects readable by everyone, or turns off a guardrail that blocks public access:

- **S3** (`@aws-sdk/client-s3`, `aws-sdk`): an upload, `PutObjectAcl`, `PutBucketAcl` or `CreateBucket` with a public `ACL`; a `PutBucketPolicy` whose literal policy allows Principal `*` to read or write objects without a `Condition`; turning off S3 Block Public Access (`PutPublicAccessBlock` with `BlockPublicPolicy` and `RestrictPublicBuckets` both `false` or omitted, or `DeletePublicAccessBlock`), which grants nothing itself but lets public ACLs and policies take effect.
- **Google Cloud Storage** (`@google-cloud/storage`): an upload with `predefinedAcl: 'publicRead'` or `public: true`; `file.makePublic()` or `bucket.makePublic()`; `acl.add` for `allUsers` or `allAuthenticatedUsers`; `acl.readers.addAllUsers()`; an `iam.setPolicy` binding that lists `allUsers` or `allAuthenticatedUsers`.
- **Azure Blob Storage** (`@azure/storage-blob`): `create`, `createIfNotExists` or `createContainer` with `access: 'blob'` or `'container'`, and `setAccessPolicy('blob' | 'container')`. `blob` lets anyone read blobs by URL; `container` also lets anyone list them. Neither grants writes.
- **MinIO** (`minio`): `setBucketPolicy` with a public policy, and `putObject` or `fPutObject` metadata with a public `x-amz-acl`.

Bucket, policy and container calls are reported only when the receiver or command comes from the library's import or type, so a look-alike `makePublic()` or `create({ access })` on another object stays quiet. Policies built at run time are not judged. A policy statement with a `Condition` is skipped, but unconditional public grants in the same policy are still reported.

Not covered: S3 `GrantRead` or `GrantFullControl` to the AllUsers group URI (rare next to canned ACLs) and bucket settings in infrastructure code (Terraform buckets are covered by `terraform-storage-bucket-public`). Cloudflare R2, DigitalOcean Spaces and other S3-compatible stores are covered when they are called through the S3 SDK or MinIO client.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## How to review or fix

Keep objects private and hand out short-lived presigned URLs. Read-only access to keys, buckets or containers named like public assets is contextual; public write access (a read-write ACL, or a policy or IAM role that allows writes) never is.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "storage-object-public-acl": "off" }
}
```
