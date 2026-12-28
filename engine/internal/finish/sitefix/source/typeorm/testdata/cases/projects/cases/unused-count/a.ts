export async function run() {
  const [rows, _total] = await users.findAndCount({ take: 5 });
  return rows;
}
