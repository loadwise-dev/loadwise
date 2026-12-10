// Archive encryption and the metrics connections. Options come from shorthand properties and
// percent-encoded connection strings.
import CryptoJS from 'crypto-js';
import { MongoClient } from 'mongodb';

const mode = CryptoJS.mode.ECB;

export function sealLegacy(message: string, key: string) {
  return CryptoJS.AES.encrypt(message, key, { mode }).toString(); // expect: insecure-cipher
}

export async function sealRecord(key: CryptoKey, data: Uint8Array) {
  const iv = new Uint8Array(12).fill(1);
  return crypto.subtle.encrypt({ name: 'AES-GCM', iv }, key, data); // expect: insecure-cipher
}

export async function sealFresh(key: CryptoKey, data: Uint8Array) {
  const iv = crypto.getRandomValues(new Uint8Array(12));
  return crypto.subtle.encrypt({ name: 'AES-GCM', iv }, key, data); // clean: insecure-cipher
}

const verifiedOptions = { tlsInsecure: false };

export const metrics = new MongoClient('mongodb://metrics:27017/app?tlsInsecure=true', verifiedOptions); // clean: tls-verification-disabled

export const legacy = new MongoClient('mongodb://legacy:27017/app?tls%49nsecure=%74rue'); // expect: tls-verification-disabled
