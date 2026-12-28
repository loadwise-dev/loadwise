function check(input) {
  if (input.kind === 1 && input.flag) return 0;
  if (input.kind === 2) return 0;
  input.step = 1;
  if (input.someRatherLongPropertyName.anotherFairlyLongPropertyName === 1) return 1;
  if (input.someRatherLongPropertyName.anotherFairlyLongPropertyName === 2) return 1;
  if (input.level === 0) input.step += 0;
  if (input.level === 1) input.step += 1;
  if (input.level === 2) input.step += 2;
  if (input.level === 3) input.step += 3;
  if (input.level === 4) input.step += 4;
  if (input.level === 5) input.step += 5;
  if (input.level === 6) input.step += 6;
  if (input.level === 7) input.step += 7;
  if (input.level === 8) input.step += 8;
  if (input.level === 9) input.step += 9;
  if (input.level === 10) input.step += 10;
  if (input.level === 11) input.step += 11;
  if (input.level === 12) input.step += 12;
  return input.step;
}
module.exports = { check };