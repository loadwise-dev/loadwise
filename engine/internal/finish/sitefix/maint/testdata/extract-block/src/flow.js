function log(value) {
  return value;
}

export function countCells(rows, limit) {
  const counts = new Map();
  for (const row of rows) {
    log(row.id);
    for (const cell of row.cells) {
      log(cell.key);
      if (cell.value > limit) {
        counts.set(cell.key, (counts.get(cell.key) || 0) + 1);
        if (cell.flag) {
          log(cell.key);
        }
        log(cell.key);
      }
      log(row.id);
    }
    log(row.id);
  }
  return counts;
}

export class Tracker {
  constructor() {
    this.items = [];
  }
  track(rows) {
    for (const row of rows) {
      log(row);
      if (row.id) {
        log(row.id);
        for (const cell of row.cells) {
          if (cell.flag) {
            this.items.push(cell);
          }
          log(cell);
        }
        log(row.id);
      }
      log(row);
    }
  }
}

export function noSemicolons(rows) {
  for (const row of rows) {
    log(row)
    if (row.id) {
      log(row.id)
      for (const cell of row.cells) {
        if (cell.flag) {
          log(cell)
        }
        log(cell)
      }
      log(row.id)
    }
    log(row)
  }
}
