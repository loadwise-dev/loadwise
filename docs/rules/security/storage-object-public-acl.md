---
id: storage-object-public-acl
title: storage-object-public-acl
description: "A storage upload makes the object publicly readable."
checker: security
group: "Rules"
impact: high
fixable: manual
---

## What it flags

A storage call makes a bucket or its objects readable by everyone:

- **S3** (`@aws-sdk/client-s3`, `aws-sdk`): an upload, `PutObjectAcl`, `PutBucketAcl` or `CreateBucket` with a public `ACL`; a `PutBucketPolicy` whose literal policy allows Principal `*` to read or write objects without a `Condition`; `PutPublicAccessBlock` with all four flags `false`, or `DeletePublicAccessBlock`.
- **Google Cloud Storage** (`@google-cloud/storage`): an upload with `predefinedAcl: 'publicRead'` or `public: true`; `file.makePublic()` or `bucket.makePublic()`; `acl.add` for `allUsers` or `allAuthenticatedUsers`; `acl.readers.addAllUsers()`; an `iam.setPolicy` binding that lists `allUsers` or `allAuthenticatedUsers`.
- **Azure Blob Storage** (`@azure/storage-blob`): `create`, `createIfNotExists` or `createContainer` with `access: 'blob'` or `'container'`, and `setAccessPolicy('blob' | 'container')`.
- **MinIO** (`minio`): `setBucketPolicy` with a public policy, and `putObject` or `fPutObject` metadata with a public `x-amz-acl`.

Bucket, policy and container calls are reported only when the receiver or command comes from the library's import or type, so a look-alike `makePublic()` or `create({ access })` on another object stays quiet. Policies built at run time, or with a `Condition`, are not judged.

Not covered: S3 `GrantRead` or `GrantFullControl` to the AllUsers group URI (rare next to canned ACLs) and bucket settings in infrastructure code (Terraform buckets are covered by `terraform-storage-bucket-public`). Cloudflare R2, DigitalOcean Spaces and other S3-compatible stores are covered when they are called through the S3 SDK or MinIO client.

## How to review or fix

Keep objects private and hand out short-lived presigned URLs. Read-only access to keys, buckets or containers named like public assets is contextual; public write access (a read-write ACL, a policy or IAM role that allows writes, Azure `container` access that also lists blobs) never is.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "storage-object-public-acl": "off" }
}
```
