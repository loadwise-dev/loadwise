---
id: upload-client-filename
title: upload-client-filename
description: "A file upload is stored under the original name supplied by the client."
checker: security
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

An upload is saved under the client's file name, so same-named uploads overwrite each other and the client picks the extension. A name kept as is or only re-cased, trimmed or with characters replaced counts; a generated prefix or a generated name with the original extension does not.

It covers:

- multer `diskStorage({ filename })` callbacks that pass `file.originalname` to the callback.
- busboy `file` listeners: `info.filename` (or `{ filename }`) in busboy 1.x, and the file name argument of busboy 0.x `new Busboy()`.
- formidable: a `filename` option that returns `part.originalFilename` or `name + ext`, and a `File`'s `originalFilename`.
- `@fastify/multipart` `filename`, the `filename` of an h3 `MultiPartData` passed on to a helper (a part read in the same handler is request data, so `path-traversal` reports that write), and the Web `File`'s `name` (for example from `formData.get('file') as File`).
- AdonisJS `file.move(dir, { name: file.clientName })` and `file.moveToDisk(…)` with the client's name.

Outside multer and formidable's option, the name must be the last segment of an fs write destination (`createWriteStream`, `writeFile`, `outputFile`, `rename`, `copyFile`, `copy`, `move`), directly, through `path.join`/`path.resolve`, or after a `/` in a template or concatenation. When the taint analysis already traces the destination, `path-traversal` reports the write instead, so it gets one finding. Except for busboy's listener shape and formidable's option, the upload object must be typed by its package.

Left out: an Adonis `move` without a `name` (Adonis 6 generates one), and `express-fileupload` `file.mv(…)`.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "upload-client-filename": "off" }
}
```
