// Report downloads and retries through clients beside fetch. Positives buffer a whole download only
// to write it out, or retry with no delay; negatives stream the body or use it for more than a write.
import { writeFile } from 'node:fs/promises';
import axios from 'axios';
import got from 'got';
import superagent from 'superagent';

export async function saveReport(url: string, path: string) {
  const response = await axios.get(url, { responseType: 'arraybuffer', timeout: 5000 }); // expect: whole-payload-in-memory
  await writeFile(path, response.data);
}

export async function reportSize(url: string) {
  const response = await axios.get(url, { responseType: 'arraybuffer', timeout: 5000 }); // clean: whole-payload-in-memory
  return response.data.byteLength;
}

export async function saveInvoice(url: string, path: string) {
  await writeFile(path, await got(url, { timeout: { request: 5000 } }).buffer()); // expect: whole-payload-in-memory
}

export async function invoiceChecksum(url: string) {
  const bytes = await got(url, { timeout: { request: 5000 } }).buffer(); // clean: whole-payload-in-memory
  return bytes.reduce((sum, byte) => sum + byte, 0);
}

export async function loadStatus(url: string) {
  return superagent.get(url).timeout(3000).retry(3); // expect: retry-without-backoff
}

export async function loadStatusOnce(url: string) {
  return superagent.get(url).timeout(3000).retry(0); // clean: retry-without-backoff
}
