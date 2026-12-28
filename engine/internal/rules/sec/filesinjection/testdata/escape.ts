export function a(s: string) {
  return s.replace(/"/g, '\\"');
}
export function b(s: string) {
  return s.replaceAll("'", "\\'");
}
export function c(s: string) {
  return s.replace('"', '\\"');
}
export function d(s: string) {
  return s.replace(/\\/g, '\\\\').replace(/"/g, '\\"');
}
export function e(s: string) {
  return s.replace(/["']/g, '\\$&');
}
export function f(s: string) {
  return s.replace(/</g, '&lt;');
}
export function g(s: string) {
  const t = s.trim();
  return t.replace(/\|/g, '\\|');
}
export function h(lines: string[]) {
  return lines.map((line) => line.replaceAll('\n', '\\n'));
}
export function i(s: string) {
  if (s.replace(/"/g, '\\"') === 'x') return 1;
  return JSON.stringify(s.replace(/"/g, '\\"'));
}
export function j(s: string) {
  let t = s;
  t = t.replace(/\\/g, '\\\\');
  return t.replace(/'/g, "\\'");
}
export function k(s: string) {
  let t = s;
  if (s.length > 3) t = t.trim();
  return t.replace(/'/g, "\\'");
}
export function l(s: string) {
  return s.replace(/[|]/g, '\\|');
}
export function m(s: string) {
  return s.replace(/\u0022/g, '\\"');
}
export function n(s: string) {
  const q = /`/g;
  return s.replace(q, '\\`');
}
export function o(s: string) {
  return s.replace(/%/g, '%25');
}
export function p(s: string) {
  return s.split('\\').join('\\\\').replaceAll('"', '\\"');
}
export function q(items: string[]) {
  return items.map((x) => x.replace(/\\/g, '\\\\')).map((y) => y.replaceAll('"', '\\"'));
}
export function r(s: string) {
  return encodeURIComponent(s).replace(/'/g, "\\'");
}
export function s2(s: string) {
  return s.slice(0, 3) + s.slice(3).replace(/"/g, '\\"');
}
const replacer = (key: string, value: string) => value.replace(/"/g, '\\"');
export const out = JSON.stringify({ a: 1 }, replacer);
export function t(s: string) {
  return s.replace(/\//g, '\\/');
}
export function u(s: string) {
  return s.replace(/&/g, '&amp;').replace(/"/g, '&quot;').replace(/</g, '\\<');
}
export function v(s: string) {
  return s.replaceAll(/\n/g, '\\n');
}
export function w(s: string) {
  return s.replace(/"/, '&quot;');
}
export function x(s: string) {
  return s.replace(/["]/, '\\"');
}
