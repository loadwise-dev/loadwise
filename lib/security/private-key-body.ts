// Decides whether a private key block holds a complete key, so that only a usable key is confirmed. Documentation,
// form placeholders and truncated excerpts keep the header and some base64 but not a whole key structure, and a
// public key or unrelated data under a private key header holds no private key material.
// The body length is capped (keys are a few kilobytes) so a header without an end line costs bounded work.
import { createPrivateKey } from 'node:crypto';

const blockPattern =
  /-----BEGIN ((?:[A-Z0-9]+ )*)PRIVATE KEY( BLOCK)?-----([\s\S]{0,20000}?)-----END \1PRIVATE KEY\2-----/y;
// Text read from a source file can keep its string escapes and concatenations.
const escapedLineBreak = /\\[rn]/g;
const stringJoin = /["'`]\s*\+\s*["'`]/g;
const armorHeader = /^[A-Za-z-]+: .*$/gm;
const base64Body = /^[A-Za-z0-9+/]+={0,2}$/;
const pemLineLength = 64;
const openSshMagic = 'openssh-key-v1\0';
const openSshUnencrypted = 'none';
const derSequenceTag = 0x30;
const derOctetStringTag = 0x04;
const cipherBlockBytes = 8;
// chacha20-poly1305 and AES-GCM append a 16-byte authentication tag after the encrypted private section.
const authenticationTagBytes = 16;
// OpenPGP packet tags of a secret key and a secret subkey (RFC 9580, section 5).
const secretKeyPacketTags = new Set([5, 7]);
// Words of a binding name that mark its value as a stand-in rather than a key in use.
const placeholderNameWords = new Set([
  'placeholder',
  'holder',
  'example',
  'examples',
  'sample',
  'samples',
  'dummy',
  'fake',
]);
// The last `name:` or `name =` before a key block is the binding the block is stored under.
const bindingNameRun = /[\w$-]+/g;
const bindingSeparator = /["'`]?\s*[:=]/y;
const bindingNameStart = /[A-Za-z_$]/;

function decodeBody(rawBody: string): Buffer | undefined {
  const body = rawBody.replaceAll(/\s+/g, '');
  if (!body || body.length % 4 !== 0 || !base64Body.test(body)) return;
  return Buffer.from(body, 'base64');
}

interface DerElement {
  tag: number;
  contentStart: number;
  end: number;
}

function readDerElement(bytes: Buffer, offset: number): DerElement | undefined {
  if (offset + 2 > bytes.length) return;
  const first = bytes[offset + 1];
  if (first < 0x80) return { tag: bytes[offset], contentStart: offset + 2, end: offset + 2 + first };
  const lengthBytes = first & 0x7f;
  if (lengthBytes === 0 || lengthBytes > 4 || offset + 2 + lengthBytes > bytes.length) return;
  const contentStart = offset + 2 + lengthBytes;
  return { tag: bytes[offset], contentStart, end: contentStart + bytes.readUIntBE(offset + 2, lengthBytes) };
}

// An encrypted PKCS#8 key cannot be opened without its passphrase, so its EncryptedPrivateKeyInfo structure is
// checked instead: one SEQUENCE of an algorithm SEQUENCE and a non-empty OCTET STRING of cipher text.
function isEncryptedPrivateKeyInfo(bytes: Buffer): boolean {
  const outer = readDerElement(bytes, 0);
  if (outer?.tag !== derSequenceTag || outer.end !== bytes.length) return false;
  const algorithm = readDerElement(bytes, outer.contentStart);
  if (algorithm?.tag !== derSequenceTag || algorithm.end > outer.end) return false;
  const cipherText = readDerElement(bytes, algorithm.end);
  return (
    cipherText?.tag === derOctetStringTag && cipherText.end === outer.end && cipherText.end > cipherText.contentStart
  );
}

// PKCS#1, PKCS#8, SEC1 and DSA keys are opened with the platform's key parser, which rejects a public key, a
// truncated body or unrelated DER under a private key header.
function holdsPrivateKey(label: string, bytes: Buffer): boolean {
  const lines = bytes.toString('base64').match(new RegExp(`.{1,${pemLineLength}}`, 'g')) ?? [];
  const pem = `-----BEGIN ${label}PRIVATE KEY-----\n${lines.join('\n')}\n-----END ${label}PRIVATE KEY-----\n`;
  try {
    createPrivateKey({ key: pem, format: 'pem' });
    return true;
  } catch {
    return false;
  }
}

// openssh-key-v1: magic, cipher, kdf, kdf options, key count, the public keys, then the private section, which ends
// the buffer (an authenticated cipher appends its tag after it). At least one key and a private section are needed;
// an unencrypted section opens with two equal check integers.
function isCompleteOpenSsh(bytes: Buffer): boolean {
  if (bytes.toString('latin1', 0, openSshMagic.length) !== openSshMagic) return false;
  let offset = openSshMagic.length;
  const readString = (): Buffer | undefined => {
    if (offset + 4 > bytes.length) return undefined;
    const start = offset + 4;
    const end = start + bytes.readUInt32BE(offset);
    if (end > bytes.length) return undefined;
    offset = end;
    return bytes.subarray(start, end);
  };
  const cipher = readString()?.toString('latin1');
  if (cipher === undefined || !readString() || !readString() || offset + 4 > bytes.length) return false;
  const keyCount = bytes.readUInt32BE(offset);
  offset += 4;
  if (keyCount === 0) return false;
  for (let key = 0; key < keyCount; key++) if (!readString()?.length) return false;
  const privateSection = readString();
  if (!privateSection?.length || privateSection.length % cipherBlockBytes !== 0) return false;
  if (cipher !== openSshUnencrypted) return [0, authenticationTagBytes].includes(bytes.length - offset);
  return offset === bytes.length && privateSection.readUInt32BE(0) === privateSection.readUInt32BE(4);
}

interface PacketLength {
  length: number;
  offset: number;
}

// A new-format header gives one, two or five length octets; partial lengths (224-254) never close a key packet.
function newFormatLength(bytes: Buffer, offset: number): PacketLength | undefined {
  const first = bytes[offset];
  if (first === undefined) return undefined;
  if (first < 192) return { length: first, offset: offset + 1 };
  if (first < 224) return { length: (first - 192) * 256 + (bytes[offset + 1] ?? Number.NaN) + 192, offset: offset + 2 };
  if (first !== 255 || offset + 5 > bytes.length) return undefined;
  return { length: bytes.readUInt32BE(offset + 1), offset: offset + 5 };
}

// An old-format header carries the size of its length field in the tag's two low bits.
function oldFormatLength(bytes: Buffer, tag: number, offset: number): PacketLength | undefined {
  const lengthBytes = [1, 2, 4][tag & 0x03];
  if (lengthBytes === undefined || offset + lengthBytes > bytes.length) return undefined;
  return { length: bytes.readUIntBE(offset, lengthBytes), offset: offset + lengthBytes };
}

// An OpenPGP block is a run of packets; each header gives its body length, and the last one ends the data. Only a
// secret key or secret subkey packet holds private key material.
function isCompleteOpenPgp(bytes: Buffer): boolean {
  let offset = 0;
  let hasSecretKey = false;
  while (offset < bytes.length) {
    const tag = bytes[offset];
    if (!(tag & 0x80)) return false;
    const newFormat = Boolean(tag & 0x40);
    const header = newFormat ? newFormatLength(bytes, offset + 1) : oldFormatLength(bytes, tag, offset + 1);
    if (!header || !Number.isFinite(header.length)) return false;
    const packetTag = newFormat ? tag & 0x3f : (tag >> 2) & 0x0f;
    if (secretKeyPacketTags.has(packetTag) && header.length > 0) hasSecretKey = true;
    offset = header.offset + header.length;
  }
  return offset === bytes.length && hasSecretKey;
}

function isCompleteBlock(label: string, armored: boolean, rawBody: string): boolean {
  const body = rawBody.replaceAll(escapedLineBreak, '\n').replaceAll(stringJoin, '');
  // An OpenPGP block ends with a "=XXXX" checksum line after its body.
  const withoutChecksum = armored ? body.replace(/\n=[A-Za-z0-9+/]{4}\s*$/, '') : body;
  // Legacy encrypted PEM (Proc-Type headers) holds cipher text, which has no inner structure to check.
  const legacyEncrypted = /Proc-Type:\s*4,ENCRYPTED/.test(body);
  const bytes = decodeBody(withoutChecksum.replaceAll(armorHeader, ''));
  if (!bytes) return false;
  if (armored) return isCompleteOpenPgp(bytes);
  if (label === 'OPENSSH ') return isCompleteOpenSsh(bytes);
  if (legacyEncrypted) return bytes.length > 0 && bytes.length % cipherBlockBytes === 0;
  if (label === 'ENCRYPTED ') return isEncryptedPrivateKeyInfo(bytes);
  return holdsPrivateKey(label, bytes);
}

/** True when the private key block that starts at `index` decodes to a complete key structure. */
function isCompletePrivateKeyAt(text: string, index: number): boolean {
  blockPattern.lastIndex = index;
  const match = blockPattern.exec(text);
  return match !== null && isCompleteBlock(match[1], Boolean(match[2]), match[3]);
}

/** True when `text` holds a private key block whose body decodes to a complete key structure. */
function hasCompletePrivateKey(text: string): boolean {
  for (let index = text.indexOf('-----BEGIN '); index !== -1; index = text.indexOf('-----BEGIN ', index + 1))
    if (isCompletePrivateKeyAt(text, index)) return true;
  return false;
}

// `keyPlaceholder`, `KEY_PLACEHOLDER` and `key-placeholder` give the same words; `stakeholder` stays one word.
function nameWords(name: string): string[] {
  return name
    .replaceAll(/([a-z0-9])([A-Z])/g, '$1 $2')
    .replaceAll(/(?<=[A-Z])([A-Z][a-z])/g, ' $1')
    .toLowerCase()
    .split(/[^a-z0-9]+/);
}

/** True when a binding or key name has a word that marks its value as a placeholder or sample. */
function isPlaceholderBindingName(name: string): boolean {
  return nameWords(name).some((word) => placeholderNameWords.has(word));
}

/** The name a key block is bound to, from the text before it on its line (`privateKey: "`), when there is one. */
function bindingNameBefore(linePrefix: string): string | undefined {
  let name: string | undefined;
  for (const run of linePrefix.matchAll(bindingNameRun)) {
    bindingSeparator.lastIndex = run.index + run[0].length;
    if (!bindingSeparator.test(linePrefix)) continue;
    const start = run[0].search(bindingNameStart);
    if (start >= 0) name = run[0].slice(start);
  }
  return name;
}

export { bindingNameBefore, hasCompletePrivateKey, isCompletePrivateKeyAt, isPlaceholderBindingName };
