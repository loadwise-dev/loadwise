export async function run() {
  /** @type {[object[], number]} */
  const [rows, _total] = await users.findAndCount({ take: 5 });
  return rows;
}
