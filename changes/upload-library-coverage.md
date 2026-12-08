---
section: Changed
---

Reliability rule `upload-without-size-limit` now also reports busboy without `limits.fileSize` (with the same size-limit fix) and h3 `readMultipartFormData`, which has no size limit, unless the handler reads `content-length`. Security rule `upload-client-filename` now also reports uploads written to disk under the client's file name from busboy, formidable (including its `filename` rename option), `@fastify/multipart`, h3 `readMultipartFormData`, the Web `File` and AdonisJS `file.move(…, { name: file.clientName })`.
