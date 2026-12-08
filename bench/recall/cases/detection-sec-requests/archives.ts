// Upload routes that unpack customer archives and the bundled theme archive.
import express from 'express';
import fs from 'node:fs';
import path from 'node:path';
import AdmZip from 'adm-zip';
import * as tar from 'tar';

const app = express();
const UPLOAD_ROOT = '/srv/uploads';

app.post('/imports/zip', (req, res) => {
  for (const entry of new AdmZip(req.body.archivePath).getEntries()) {
    fs.writeFileSync(path.join(UPLOAD_ROOT, entry.entryName), entry.getData()); // expect: zip-slip-extraction
  }
  res.sendStatus(204);
});

app.post('/imports/zip/safe', (req, res) => {
  for (const entry of new AdmZip(req.body.archivePath).getEntries()) {
    const target = path.resolve(UPLOAD_ROOT, entry.entryName);
    if (!target.startsWith(UPLOAD_ROOT + path.sep)) continue;
    fs.writeFileSync(target, entry.getData()); // clean: zip-slip-extraction
  }
  res.sendStatus(204);
});

app.post('/imports/tar', async (req, res) => {
  await tar.x({ file: req.body.archivePath, cwd: UPLOAD_ROOT, preservePaths: true }); // expect: zip-slip-extraction
  res.sendStatus(204);
});

app.post('/imports/tar/safe', async (req, res) => {
  await tar.x({ file: req.body.archivePath, cwd: UPLOAD_ROOT, strip: 1 }); // clean: zip-slip-extraction
  res.sendStatus(204);
});
