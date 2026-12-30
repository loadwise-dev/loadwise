import { isUtf8 } from 'node:buffer';

const quotedEscapes: Readonly<Record<string, number>> = {
  a: 7,
  b: 8,
  t: 9,
  n: 10,
  v: 11,
  f: 12,
  r: 13,
  '"': 34,
  '\\': 92,
};

// Git C-quotes a path holding `"`, `\` or control characters even with core.quotepath=false; octal
// escapes are UTF-8 bytes.
function unquoteGitPath(name: string) {
  if (name.length < 2 || !name.startsWith('"') || !name.endsWith('"')) return name;
  const bytes: number[] = [];
  const body = name.slice(1, -1);
  for (let index = 0; index < body.length; index += 1) {
    if (body[index] !== '\\') {
      const codePoint = body.codePointAt(index) ?? 0;
      const ch = String.fromCodePoint(codePoint);
      bytes.push(...Buffer.from(ch, 'utf8'));
      if (ch.length === 2) index += 1;
    } else if (/[0-3][0-7]{2}/.test(body.slice(index + 1, index + 4))) {
      bytes.push(Number.parseInt(body.slice(index + 1, index + 4), 8));
      index += 3;
    } else if (index + 1 < body.length) {
      const byte = quotedEscapes[body[index + 1]];
      if (byte === undefined) return name;
      bytes.push(byte);
      index += 1;
    } else return name;
  }
  const decoded = Buffer.from(bytes);
  return isUtf8(decoded) ? decoded.toString('utf8') : name;
}

export { unquoteGitPath };
