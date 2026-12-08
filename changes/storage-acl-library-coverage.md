---
section: Changed
---

Security rule `storage-object-public-acl` now also flags public bucket and object access set outside uploads: S3 `PutObjectAcl`, `PutBucketAcl` and `CreateBucket` with a public ACL, bucket policies that allow Principal `*` without a condition, and turning Block Public Access off; Google Cloud Storage `makePublic()`, ACL grants to `allUsers` and IAM bindings for `allUsers`; Azure Blob containers created or set with `blob` or `container` access; and MinIO public bucket policies and `x-amz-acl` upload metadata. Each call needs an import or type from its library, and read-only access to buckets named like public assets stays contextual.
