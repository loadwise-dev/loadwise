export function run() {
  const text = JSON.stringify({ a: 1 });
  const copy = JSON.parse(text);
  return copy;
}
