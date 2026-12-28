export async function run(ids) {
  for (const id of /** @type {string[]} */ (ids)) {
    const user = await prisma.user.findUnique({ where: { id } });
    use(user);
  }
}
