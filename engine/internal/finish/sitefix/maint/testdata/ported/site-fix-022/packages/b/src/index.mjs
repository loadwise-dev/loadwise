function toSlug(input) {
  const parts = [];
  for (const word of input.split(' ')) {
    if (word.length === 0) continue;
    const lower = word.toLowerCase();
    if (lower === 'the') continue;
    parts.push(lower.replace(/[^a-z0-9]/g, ''));
  }
  const joined = parts.join('-');
  if (joined.length > 80) return joined.slice(0, 80);
  return joined;
}
export const title = (input) => toSlug(input).toUpperCase();
