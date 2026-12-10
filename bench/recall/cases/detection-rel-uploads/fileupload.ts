// Upload middleware for the profile and import endpoints.
import fileUpload from 'express-fileupload';
import * as h3 from 'h3';

const MAX_UPLOAD_BYTES = 5 * 1024 * 1024;

export const profileUploads = fileUpload({ useTempFiles: true }); // expect: upload-without-size-limit

export const importUploads = fileUpload({ limits: { fileSize: MAX_UPLOAD_BYTES } }); // clean: upload-without-size-limit

export async function readImport(event: unknown) {
  return h3.readMultipartFormData(event); // expect: upload-without-size-limit
}
