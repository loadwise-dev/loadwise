// Field encryption for stored customer notes. Each cipher must be AES in an authenticated or
// randomized mode with a fresh IV per message.
import CryptoJS from 'crypto-js';
import forge from 'node-forge';

export function sealLegacyNote(note: string, key: string) {
  return CryptoJS.TripleDES.encrypt(note, key).toString(); // expect: insecure-cipher
}

export function sealNote(note: string, key: string) {
  return CryptoJS.AES.encrypt(note, key).toString(); // clean: insecure-cipher
}

export function sealExportBlock(block: string, key: string) {
  return CryptoJS.AES.encrypt(block, key, { mode: CryptoJS.mode.ECB }).toString(); // expect: insecure-cipher
}

export function exportCipher(key: string) {
  return forge.cipher.createCipher('DES-CBC', key); // expect: insecure-cipher
}

export function archiveCipher(key: string) {
  return forge.cipher.createCipher('AES-GCM', key); // clean: insecure-cipher
}

const ZERO_IV = new Uint8Array(12);

export async function sealAttachment(key: CryptoKey, data: Uint8Array) {
  return crypto.subtle.encrypt({ name: 'AES-GCM', iv: ZERO_IV }, key, data); // expect: insecure-cipher
}

export async function sealAttachmentSafely(key: CryptoKey, data: Uint8Array) {
  const iv = new Uint8Array(12);
  crypto.getRandomValues(iv);
  return crypto.subtle.encrypt({ name: 'AES-GCM', iv }, key, data); // clean: insecure-cipher
}
