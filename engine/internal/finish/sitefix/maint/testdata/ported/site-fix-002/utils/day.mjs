export function sameDay(first, second) {
  const left = new Date(first);
  const right = new Date(second);
  return left.getUTCFullYear() === right.getUTCFullYear() && left.getUTCDate() === right.getUTCDate();
}
