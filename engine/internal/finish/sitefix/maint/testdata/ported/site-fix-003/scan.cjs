function scan(grid) {
  let hits = 0;
  for (const row of grid) {
    for (const cell of row) {
      for (const part of cell) {
        if (part) hits++;
      }
    }
  }
  return hits;
}
module.exports = { scan };