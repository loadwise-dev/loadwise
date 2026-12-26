function score(input) {
  let points = 0;
  const record = input;
  if (!record.name) record.name = "anonymous";
  if (input.blocked) return -1;
  if (input.deleted) return -1;
  const verified = input.email ? true : false;
  if (input.level === 0) points += 0;
  if (input.level === 1) points += 1;
  if (input.level === 2) points += 2;
  if (input.level === 3) points += 3;
  if (input.level === 4) points += 4;
  if (input.level === 5) points += 5;
  if (input.level === 6) points += 6;
  if (input.level === 7) points += 7;
  if (input.level === 8) points += 8;
  if (input.level === 9) points += 9;
  if (input.level === 10) points += 10;
  if (input.level === 11) points += 11;
  if (input.level === 12) points += 12;
  return points + (verified ? 1 : 0);
}
module.exports = { score };