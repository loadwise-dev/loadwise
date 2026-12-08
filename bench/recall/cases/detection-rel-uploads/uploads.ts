// Multipart parsing for the avatar and attachment endpoints.
import busboy from 'busboy';
import { readMultipartFormData } from 'h3';

const MAX_UPLOAD_BYTES = 5 * 1024 * 1024;

interface UploadEvent {
  headers: { get(name: string): string | null };
}

export function avatarParser(headers: Record<string, string>) {
  return busboy({ headers }); // expect: upload-without-size-limit
}

export function attachmentParser(headers: Record<string, string>) {
  return busboy({ headers, limits: { fileSize: MAX_UPLOAD_BYTES, files: 1 } }); // clean: upload-without-size-limit
}

export async function readAttachments(event: UploadEvent) {
  return readMultipartFormData(event); // expect: upload-without-size-limit
}

export async function readAvatar(event: UploadEvent) {
  if (Number(event.headers.get('content-length')) > MAX_UPLOAD_BYTES) throw new Error('Upload too large');
  return readMultipartFormData(event); // clean: upload-without-size-limit
}
