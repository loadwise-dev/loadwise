// Upload index on Mongoose. The positive lists every upload with its file bytes; the negative selects
// the list fields.
import { Schema, model } from 'mongoose';

const uploadSchema = new Schema({ name: String, contentType: String, data: Buffer, extra: Schema.Types.Mixed });
const Upload = model('Upload', uploadSchema);

export async function listUploads() {
  return await Upload.find({}).sort({ name: 1 }).lean(); // expect: list-query-overfetch
}

export async function listUploadNames() {
  return await Upload.find({}).select('name contentType').lean(); // clean: list-query-overfetch
}
