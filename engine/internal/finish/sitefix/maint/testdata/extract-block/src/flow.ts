interface Cell {
  key: string;
  value: number;
  flag: boolean;
}
interface Row {
  id: string;
  cells: Cell[];
}
type Kind = 'alpha' | 'beta';
declare function log(value: unknown): void;

export function countCells(rows: Row[], limit: number) {
  const counts = new Map<string, number>();
  const flagged: string[] = [];
  for (const row of rows) {
    log(row.id);
    for (const cell of row.cells) {
      log(cell.key);
      if (cell.value > limit) {
        counts.set(cell.key, (counts.get(cell.key) ?? 0) + 1);
        if (cell.flag) {
          flagged.push(cell.key);
        }
        log(cell.key);
      }
      log(row.id);
    }
    log(row.id);
  }
  return { counts, flagged };
}

export function collectKeys(rows: Row[]) {
  for (const row of rows) {
    if (row.id) {
      log(row.id);
      const seen = new Set<string>();
      for (const cell of row.cells) {
        while (cell.value > 0) {
          if (cell.flag) {
            seen.add(cell.key);
          }
          log(cell.value);
        }
      }
      log(seen);
    }
    log(row);
  }
}

export function sumValues(rows: Row[], kind: Kind) {
  let total = 0;
  for (const row of rows) {
    log(row.id);
    if (kind === 'alpha') {
      log(kind);
      for (const cell of row.cells) {
        if (cell.flag) {
          total += cell.value;
        }
        log(cell);
      }
      log(kind);
    }
    log(total);
  }
  return total;
}

export function describe(rows: Row[], options: { verbose: boolean; prefix: string }, extra: string | number) {
  for (const row of rows) {
    log(row);
    if (options.verbose) {
      log(options.prefix);
      for (const cell of row.cells) {
        if (cell.key === String(extra)) {
          log(options.prefix + cell.key + extra);
        }
        log(cell);
      }
      log(row);
    }
    log(extra);
  }
}

export class Tracker {
  private items: Cell[] = [];
  track(rows: Row[]) {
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

export function narrowed(value: string | undefined, rows: Row[]) {
  for (const row of rows) {
    log(row);
    if (value) {
      log(value);
      for (const cell of row.cells) {
        if (cell.key === value.trim()) {
          log(cell);
        }
        log(cell);
      }
      log(value);
    }
    log(row);
  }
}

export function tuples(pairs: [string, number][], lookup: Record<string, Row>) {
  for (const pair of pairs) {
    log(pair);
    if (pair[1] > 0) {
      log(pair[0]);
      for (const cell of lookup[pair[0]].cells) {
        if (cell.value === pair[1]) {
          log(cell);
        }
        log(cell);
      }
      log(pair);
    }
    log(lookup);
  }
}
