export async function run(id) {
  /** @type {object | null} */
  const existing = await users.findOneBy({ id });
  if (existing) throw new Error();
}
