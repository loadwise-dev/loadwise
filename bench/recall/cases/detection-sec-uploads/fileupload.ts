// Attachment handlers built on express-fileupload.
import { randomUUID } from 'node:crypto';
import path from 'node:path';
import type { UploadedFile } from 'express-fileupload';

const ATTACHMENT_DIR = path.resolve('/var/app/attachments');

export async function storeAttachment(file: UploadedFile) {
  await file.mv(path.join(ATTACHMENT_DIR, file.name)); // expect: upload-client-filename
}

export async function storeRenamedAttachment(file: UploadedFile) {
  await file.mv(path.join(ATTACHMENT_DIR, `${randomUUID()}${path.extname(file.name)}`)); // clean: upload-client-filename
}
