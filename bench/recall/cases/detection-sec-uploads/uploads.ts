// Upload handlers for the document library. Each stores a file the client sent.
import { randomUUID } from 'node:crypto';
import fs from 'node:fs';
import path from 'node:path';
import busboy from 'busboy';
import formidable from 'formidable';
import type { MultipartFile } from '@fastify/multipart';
import type { MultipartFile as AdonisFile } from '@adonisjs/bodyparser';

const UPLOAD_DIR = path.resolve('/var/app/uploads');

export function receiveDocuments(headers: Record<string, string>) {
  const parser = busboy({ headers });
  parser.on('file', (field, stream, info) => {
    stream.pipe(fs.createWriteStream(path.join(UPLOAD_DIR, info.filename))); // expect: upload-client-filename
  });
  return parser;
}

export function receiveScans(headers: Record<string, string>) {
  const parser = busboy({ headers });
  parser.on('file', (field, stream, info) => {
    stream.pipe(fs.createWriteStream(path.join(UPLOAD_DIR, `${randomUUID()}${path.extname(info.filename)}`))); // clean: upload-client-filename
  });
  return parser;
}

export const keepNames = formidable({
  uploadDir: UPLOAD_DIR,
  filename: (name, ext, part) => part.originalFilename ?? name, // expect: upload-client-filename
});

export const generatedNames = formidable({
  uploadDir: UPLOAD_DIR,
  keepExtensions: true,
  filename: (name, ext) => randomUUID() + ext, // clean: upload-client-filename
});

export function saveAttachment(data: MultipartFile) {
  data.file.pipe(fs.createWriteStream(`${UPLOAD_DIR}/${data.filename}`)); // expect: upload-client-filename
}

export function saveInvoice(data: MultipartFile) {
  data.file.pipe(fs.createWriteStream(`${UPLOAD_DIR}/${randomUUID()}.pdf`)); // clean: upload-client-filename
}

export async function moveAvatar(file: AdonisFile) {
  await file.move(UPLOAD_DIR, { name: file.clientName }); // expect: upload-client-filename
}

export async function moveBanner(file: AdonisFile) {
  await file.move(UPLOAD_DIR, { name: `${randomUUID()}.${file.extname}` }); // clean: upload-client-filename
}
