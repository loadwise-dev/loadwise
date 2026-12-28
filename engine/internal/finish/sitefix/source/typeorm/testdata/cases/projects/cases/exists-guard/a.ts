export async function run(id: number) {
  const existingUser = await users.findOneBy({ id });
  if (existingUser) throw new Error();
}
