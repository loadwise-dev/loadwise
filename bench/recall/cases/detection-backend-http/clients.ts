// Upstream clients beside fetch and axios. Positives send with no limit; negatives set the
// library's own timeout.
import got from 'got';
import { request } from 'undici';
import superagent from 'superagent';
import https from 'node:https';

export async function loadRates() {
  return got('https://rates.example.com/latest').json(); // expect: http-call-without-timeout
}

export async function loadRatesBounded() {
  return got('https://rates.example.com/latest', { timeout: { request: 3000 } }).json(); // clean: http-call-without-timeout
}

export async function loadStock() {
  const { body } = await request('https://stock.example.com/summary'); // expect: http-call-without-timeout
  return body.json();
}

export async function loadStockBounded() {
  const { body } = await request('https://stock.example.com/summary', { signal: AbortSignal.timeout(3000) }); // clean: http-call-without-timeout
  return body.json();
}

export async function loadPrices() {
  const response = await superagent.get('https://prices.example.com/all'); // expect: http-call-without-timeout
  return response.body;
}

export async function loadPricesBounded() {
  const response = await superagent.get('https://prices.example.com/all').timeout(3000); // clean: http-call-without-timeout
  return response.body;
}

export function pingStatus() {
  const req = https.request('https://status.example.com/ping'); // expect: http-call-without-timeout
  req.end();
}

export function pingStatusBounded() {
  const req = https.request('https://status.example.com/ping', { timeout: 3000 }); // clean: http-call-without-timeout
  req.on('timeout', () => req.destroy());
  req.end();
}
