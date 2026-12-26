function settle(order, rules) {
  let total = 0;
  if (order.level === 0) total += 0;
  if (order.level === 1) total += 1;
  if (order.level === 2) total += 2;
  if (order.level === 3) total += 3;
  if (order.level === 4) total += 4;
  if (order.level === 5) total += 5;
  if (order.level === 6) total += 6;
  if (order.level === 7) total += 7;
  if (order.level === 8) total += 8;
  if (order.level === 9) total += 9;
  if (order.level === 10) total += 10;
  if (order.level === 11) total += 11;
  if (order.level === 12) total += 12;
  for (const rule of rules) {
    if (rule.on) {
      total += rule.value;
    }
  }
  return total;
}
module.exports = { settle };