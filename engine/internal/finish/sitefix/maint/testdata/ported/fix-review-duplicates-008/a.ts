export function read(input: { a?: { list: string[] } }, name: string) {
  const parts = input.a!.list;
  const first = parts.length ? parts[0] : name;
  const lowered = first.toLowerCase();
  if (lowered === name) return parts.map((part) => part.trim());
  return [lowered];
}
