function decode(read: (name: string) => unknown) {
  const raw_first = read('first');
  const parseJsonIfString = (value: unknown): unknown =>
    typeof value === 'string' ? JSON.parse(value) : value;
  const first: unknown = parseJsonIfString(raw_first);
  const raw_second = read('second');
  const second: unknown = parseJsonIfString(raw_second);
  const raw_third = read('third');
  const third: unknown = parseJsonIfString(raw_third);
  return [first, second, third];
}