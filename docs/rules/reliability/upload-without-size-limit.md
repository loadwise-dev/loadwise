---
id: upload-without-size-limit
title: upload-without-size-limit
description: "A multer, Nest, busboy or h3 upload parser has no file size limit."
checker: reliability
group: "Source rules"
impact: high
fixable: inline
---

## What it flags

An upload parser accepts files of any size, so one large upload can exhaust memory or disk. A global `MulterModule.register({ limits })` set elsewhere is not visible to the check.

It covers:

- multer and the Nest `FileInterceptor`, `FilesInterceptor`, `FileFieldsInterceptor` and `AnyFilesInterceptor` helpers without `limits.fileSize`.
- busboy (`busboy({ headers })`) without `limits.fileSize`; busboy accepts files of any size by default. The inline fix adds the same limit.
- express-fileupload (`fileUpload()`) without `limits.fileSize`; it accepts files of any size by default and holds each one in memory unless `useTempFiles` is set. The inline fix adds the same limit.
- h3 `readMultipartFormData(event)`, imported by name or called as `h3.readMultipartFormData(event)`, which reads the whole body into memory and takes no size option. It stays quiet when an earlier statement of the handler rejects large requests before parsing: an `if` that compares the `content-length` header to an upper limit and throws or returns when the request is too large, or h3 2.x `assertBodySize(event, limit)`. The header can pass through a short chain of `const` declarations. The parser can run after the guard or in its `else` branch. It needs an explicit `h3` import (Nuxt auto-imports are not resolved). This finding has no inline fix.

Left out:

- formidable (200 MB `maxFileSize` by default) and `@fastify/multipart` (Fastify's 1 MiB `bodyLimit` by default) already cap uploads.
- Hono `c.req.parseBody()`/`formData()` and Next.js route-handler `request.formData()`: the limit is usually a `bodyLimit()` middleware, a proxy or the hosting platform (Vercel caps request bodies at 4.5 MB), none of which is visible from the handler's file.

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "upload-without-size-limit": "off" }
}
```

The inline fix adds a `MAX_UPLOAD_FILE_SIZE_BYTES` constant and passes it as `limits.fileSize`. An object with a `level` and `options` sets that constant's value. It takes a `maxBytes` option, a positive integer number of bytes. Without the option, the fix uses `10 * 1024 * 1024` (10 MiB).

```json
{
  "rules": {
    "upload-without-size-limit": { "level": "warn", "options": { "maxBytes": 52428800 } }
  }
}
```

`level` is required: `"warn"` reports findings without changing the exit code. An `overrides` entry can set a different `maxBytes` for the files it matches, and its options win over the top-level ones.
