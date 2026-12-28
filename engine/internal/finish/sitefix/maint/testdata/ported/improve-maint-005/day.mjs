export function sameDay(first, second) {
  const left = new Date(first);
  // Compare in UTC so a server time zone never shifts the day.
  const right = new Date(second);
  return left.getUTCFullYear() === right.getUTCFullYear() && left.getUTCDate() === right.getUTCDate();
}

export function sameDate(first, second) {
  const left = new Date(first);
  // Compare in UTC so a server time zone never shifts the day.
  const right = new Date(second);
  return left.getUTCFullYear() === right.getUTCFullYear() && left.getUTCDate() === right.getUTCDate();
}
