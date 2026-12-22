function first(groups) {
  for (const group of groups) {
    for (const row of group) {
      for (const cell of row) {
        if (cell.enabled) {
          if (cell.valid) {
            if (cell.last) return cell;
          }
        }
      }
    }
  }
}
module.exports = { first };