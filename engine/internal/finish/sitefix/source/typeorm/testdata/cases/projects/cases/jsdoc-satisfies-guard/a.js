export async function run(id) {
  /** @satisfies {object | null} */
  const existing = await users.findOneBy({ id });
  if (existing) throw new Error();
}
