---
id: upload-client-filename
title: upload-client-filename
description: "A file upload is stored under the original name supplied by the client."
checker: security
group: "Rules"
impact: medium
fixable: inline
---

## What it flags

An upload is saved under the client's file name, so same-named uploads overwrite each other and the client picks the extension. A name kept as is, re-cased, trimmed, with characters replaced, reduced to `path.basename(name)` or followed by a constant suffix (`${name}.txt`) counts; a generated prefix or a generated name with the original extension does not. The name may be held in a `const` or in a `let` that is never reassigned.

It covers:

- multer `diskStorage({ filename })` callbacks that pass `file.originalname` to the callback.
- busboy `file` listeners: `info.filename` (or `{ filename }`) in busboy 1.x, and the file name argument of busboy 0.x `new Busboy()`. The listener may be written inline or declared apart (`function onFile(…)`, `const onFile = …`) and passed by name.
- formidable: a `filename` option that returns `part.originalFilename` or `name + ext`, inline or as a function passed by name, and a `File`'s `originalFilename`.
- `@fastify/multipart` `filename` (also destructured from a typed parameter, `({ filename }: MultipartFile)`), the `filename` of an h3 1.x `MultiPartData` or h3 2.x multipart part passed on to a helper (a part read in the same handler is request data, so `path-traversal` reports that write), and the Web `File`'s `name` (for example from `formData.get('file') as File`).
- express-fileupload: `file.mv(path.join(dir, file.name))` and fs writes of an `UploadedFile`'s `name`.
- AdonisJS `file.move(dir, { name: file.clientName })` and `file.moveToDisk(…)` with the client's name.

Outside multer, formidable's option and express-fileupload's `mv`, the name must be the last segment of an fs write destination (`createWriteStream`, `writeFile`, `outputFile`, `rename`, `copyFile`, `copy`, `move`, also when imported under another name such as `import { writeFileSync as save }`), directly, through `path.join`/`path.resolve`, or after a `/` in a template or concatenation. When `path-traversal` reports the write, it gets that one finding; a write that `path-traversal` clears because a containment check keeps it inside the directory is still reported here, since it still overwrites earlier uploads of the same name. Except for busboy's listener shape and formidable's option, the upload object must be typed by its package.

Left out: an Adonis `move` without a `name` (Adonis 6 generates one).

This rule is hidden by default: its precision on projects Loadwise was not tuned on is not yet proven. Its findings appear with `--all-findings` and in `loadwise agent triage --include-review-first`, which lists findings the rule marks `confidence: "confirmed"` first. Set it to `"warn"` or `"error"` under `rules` in the Loadwise config to show it by default. See [Rules hidden by default](/false-positives#rules-hidden-by-default).

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "upload-client-filename": "off" }
}
```
