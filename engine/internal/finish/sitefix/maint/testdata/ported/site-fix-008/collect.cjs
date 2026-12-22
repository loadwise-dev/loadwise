function collect(rows, limit) {
  const found = [];
  for (const row of rows) {
    if (row.active) {
      for (const tag of row.tags) {
        if (tag.length > limit) {
          found.push(tag);
        }
      }
    }
  }
  return found;
}
module.exports = { collect };
