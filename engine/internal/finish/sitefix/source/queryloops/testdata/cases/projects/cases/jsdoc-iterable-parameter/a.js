/** @param {Iterable<string>} ids */
export async function run(ids) {
  for (const id of ids) {
    const user = await prisma.user.findUnique({ where: { id } });
    use(user);
  }
}
