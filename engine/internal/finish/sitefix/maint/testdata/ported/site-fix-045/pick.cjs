function pick(items, flag) {
  let total = 0;
  for (const item of items) {
    if (item) {
      if (flag || item.forced) {
        if (item.value > 1) total += item.value;
      }
    }
    total += 1;
  }
  return total;
}
module.exports = { pick };