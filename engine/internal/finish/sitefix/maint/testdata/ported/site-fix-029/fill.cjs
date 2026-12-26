function fill(rows, names) {
  for (const row of rows) {
    row.seen = true;
    for (const key of row.keys) {
      row.count = (row.count ?? 0) + 1;
      if (!(key in names) && key in row) {
        row.found = key;
        if (row[key]) row.truthy = key;
      }
    }
  }
}
module.exports = { fill };