function decode(read: (name: string) => unknown) {
  const parseJsonIfString = read;
  const raw_first = read('first');
  const first: unknown = typeof raw_first === 'string' ? JSON.parse(raw_first) : raw_first;
  const raw_second = read('second');
  const second: unknown = typeof raw_second === 'string' ? JSON.parse(raw_second) : raw_second;
  const raw_third = read('third');
  const third: unknown = typeof raw_third === 'string' ? JSON.parse(raw_third) : raw_third;
  return [first, second, third];
}