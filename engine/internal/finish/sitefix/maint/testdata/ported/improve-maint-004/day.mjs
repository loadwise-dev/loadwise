export function sameDay(first, second) {
  const left = new Date(first);
  const right = new Date(second);
  return left.getUTCFullYear() === right.getUTCFullYear() && left.getUTCDate() === right.getUTCDate();
}

export function sameDate(first, second) {
  const left = new Date(first); // parsed in the server zone
  const right = new Date(second);
  return left.getUTCFullYear() === right.getUTCFullYear() && left.getUTCDate() === right.getUTCDate();
}
