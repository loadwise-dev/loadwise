export function a1(s: string) {
  let t = s;
  if (t.length > 2) {
    t = t.replace(/\\/g, '\\\\');
  }
  return t.replace(/"/g, '\\"');
}
export function a2(s: string) {
  let t = s;
  if (t.startsWith('x')) t = t.trim();
  else t = t.replace(/\\/g, '\\\\');
  return t.replace(/"/g, '\\"');
}
export function a3(s: string) {
  let t = s;
  if (t.length > 1) {
    t = t.slice(0, 1) + t.slice(1);
  }
  return t.replace(/"/g, '\\"');
}
export function a4(s: string) {
  const k = 2;
  return s.slice(0, k) + s.slice(k);
}
export function a5(s: string) {
  let t = s,
    u = t.replace(/\\/g, '\\\\');
  return u.replace(/'/g, "\\'");
}
export function a6(s: string) {
  return s.replace(/'/g, "\\'") === 'x' ? 1 : 2;
}
export function a7(s: string) {
  return s.replace(/'/g, '&#39;').replace(/"/g, '&#x22;');
}
export function a8(s: string) {
  return s.replaceAll('<', '&lt;');
}
export function a9(s: string) {
  return s.replace(/%/g, '%25') + s.replace('%', '%25');
}
class Foo {
  replace(a: string, b: string) {
    return a + b;
  }
}
export function b1(f: Foo, s: string) {
  return f.replace('"', '\\"') + s;
}
export function b2(s: any) {
  return s.replace(/"/g, '\\"');
}
export function b3(s: string, p: string) {
  return s.replace(new RegExp(p, 'g'), '\\"');
}
function replacerLocal(key: string, value: any) {
  return typeof value === 'string' ? value.replace(/"/g, '\\"') : value;
}
export const j1 = JSON.stringify({ a: 1 }, replacerLocal);
export function b4(s: string) {
  return s.replace(/"/g, '\\"').trim().replaceAll("'", "\\'");
}
export function b5(s: string) {
  const x = s.replaceAll('\\', '\\\\');
  const y = x.replaceAll('"', '\\"');
  return y;
}
export function b6(s: string) {
  let t = s;
  t = t.replaceAll('"', '\\"');
  return t;
}
export function b7(s: string) {
  let t = s;
  t = t.replaceAll('\\', '\\\\');
  t = t.replaceAll('"', '\\"');
  return t;
}
export function b8(list: string[]) {
  return list
    .map((x) => x.trim())
    .join(',')
    .replace(/"/g, '\\"');
}
export function b9(s: string) {
  return s.replace(/"/g, '\\"');
}
export function c1(s: string) {
  return s?.replace(/"/g, '\\"');
}
export function c2(s: string) {
  return s['replace'](/"/g, '\\"');
}
export function c3(s: string) {
  const re = /"/g;
  const rep = '\\"';
  return s.replace(re, rep);
}
export function c4(s: string) {
  return (
    s.replace(/\x22/g, '\\"') + s.replace(/[\n]/g, '\\n') + s.replace(/[a-]/g, '\\a') + s.replace(/[\x41]/g, '\\a')
  );
}
export function c5(s: string) {
  return s.replaceAll('é', '\\é') + s.replace(/[&"]/g, '\\$&');
}
export function c6(s: string) {
  return s.replace(/"/g, '\\\\"').replace(/'/g, "\\'");
}
export function c7(a: string, b: string) {
  let t = a;
  t = ((t = b), t.replace(/\\/g, '\\\\'));
  return t.replace(/'/g, "\\'");
}
export { replacerLocal };
