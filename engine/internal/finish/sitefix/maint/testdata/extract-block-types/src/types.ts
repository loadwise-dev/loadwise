interface Cell {
  key: string;
  value: number;
  flag: boolean;
}
interface Row {
  id: string;
  cells: Cell[];
}
interface Generic<T> {
  item: T;
}
type Kind = 'alpha' | 'beta';
enum Color {
  Red,
  Green,
}
declare function log(value: unknown): void;
declare function makeRow(): Row;

export function typed0(rows: Row[], v: string | number) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed1(rows: Row[], v: 'a' | 'b' | 'c') {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed2(rows: Row[], v: { a: string; b?: number }) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed3(rows: Row[], v: Map<string, number[]>) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed4(rows: Row[], v: [string, number]) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed5(rows: Row[], v: Record<string, Row>) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed6(rows: Row[], v: (x: number) => string) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed7(rows: Row[], v: Kind) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed8(rows: Row[], v: readonly string[]) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed9(rows: Row[], v: Row & { extra: boolean }) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed10(rows: Row[], v: Promise<Row[]>) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed11(rows: Row[], v: Set<Kind>) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed12(rows: Row[], v: bigint) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed13(rows: Row[], v: symbol) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed14(rows: Row[], v: Date) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed15(rows: Row[], v: RegExp) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed16(rows: Row[], v: Partial<Row>) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed17(rows: Row[], v: keyof Row) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed18(rows: Row[], v: Row['cells']) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed19(rows: Row[], v: Array<{ id: string }>) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed20(rows: Row[], v: string[][]) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed21(rows: Row[], v: Color) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed22(rows: Row[], v: Color.Red) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed23(rows: Row[], v: { [key: string]: number }) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed24(rows: Row[], v: null | string) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed25(rows: Row[], v: `id-${string}`) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed26(rows: Row[], v: Omit<Row, 'id'>) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed27(rows: Row[], v: Pick<Cell, 'key' | 'value'>) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed28(rows: Row[], v: Error) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed29(rows: Row[], v: unknown) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed30(rows: Row[], v: object) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed31(rows: Row[], v: any) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed32(rows: Row[], v: boolean) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed33(rows: Row[], v: true) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed34(rows: Row[], v: 1 | 2 | 3) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed35(rows: Row[], v: Row | Cell) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed36(rows: Row[], v: Cell[] | undefined) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed37(rows: Row[], v: { nested: { deep: { value: number } } }) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed38(rows: Row[], v: ReadonlyMap<string, Cell>) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed39(rows: Row[], v: Iterable<Row>) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed40(rows: Row[], v: Generic<number>) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed41(rows: Row[], v: WeakMap<object, string>) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed42(rows: Row[], v: () => void) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed43(rows: Row[], v: new () => Row) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed44(rows: Row[], v: Kind[]) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed45(rows: Row[], v: [first: string, second?: number]) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed46(rows: Row[], v: number | Kind | null) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed47(rows: Row[], v: Lowercase<'ABC'>) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed48(rows: Row[], v: ReturnType<typeof makeRow>) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function typed49(rows: Row[], v: Awaited<Promise<Cell>>) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const cell of row.cells) {
        if (cell.flag) {
          log(v);
        }
        log(cell);
      }
      log(row.id);
    }
    log(row);
  }
}

export function generic<T extends { id: string }>(rows: T[], v: T) {
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const other of rows) {
        if (other.id === v.id) {
          log(v);
        }
        log(other);
      }
      log(row.id);
    }
    log(row);
  }
}

export function inferred(rows: Row[]) {
  const pairs = rows.map((row) => ({ id: row.id, size: row.cells.length, first: row.cells[0] }));
  for (const row of rows) {
    log(row);
    if (row.id) {
      log(row.id);
      for (const pair of pairs) {
        if (pair.id === row.id) {
          log(pair.size);
        }
        log(pair);
      }
      log(row.id);
    }
    log(row);
  }
}
