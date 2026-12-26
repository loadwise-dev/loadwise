export function afterReturn(value: number): number {
  if (value > 1) {
    return value;
    console.log('never');
    value++;
  }
  return value * 2;
  // trailing note
  const ignored = value + 1;
}

export function afterThrow(): void {
  throw new Error('stop');
  var hoisted = 1;
  function helper() {
    return hoisted;
  }
  type Alias = string;
  console.log(helper());
}

export function inSwitch(kind: string): string {
  switch (kind) {
    case 'a':
      return 'A';
      break;
    case 'b': {
      return 'B';
      console.log('after');
    }
    default:
      throw new Error(kind);
      console.log('é 🎉 unicode');
  }
}

export function inLoop(items: string[]): number {
  let count = 0;
  for (const item of items) {
    if (item === 'skip') {
      continue;
      count--;
    }
    if (item === 'stop') {
      break;
      count = -1; count = -2;
    }
    count++;
  }
  return count;
}

export const arrow = () => {
  return 1;
  let unused = 2;
  unused++;
};
