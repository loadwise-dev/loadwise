function score(input) {
  if (input.blocked) return -1;
  if (input.deleted) return -1;
  if (input.level === 0) return 0;
  if (input.level === 1) return 1;
  if (input.level === 2) return 2;
  if (input.level === 3) return 3;
  if (input.level === 4) return 4;
  if (input.level === 5) return 5;
  if (input.level === 6) return 6;
  if (input.level === 7) return 7;
  if (input.level === 8) return 8;
  if (input.level === 9) return 9;
  if (input.level === 10) return 10;
  if (input.level === 11) return 11;
  if (input.level === 12) return 12;
  if (input.level === 13) return 13;
  if (input.level === 14) return 14;
  if (input.level === 15) return 15;
  if (input.level === 16) return 16;
  if (input.level === 17) return 17;
  return input.level;
}
module.exports = { score };