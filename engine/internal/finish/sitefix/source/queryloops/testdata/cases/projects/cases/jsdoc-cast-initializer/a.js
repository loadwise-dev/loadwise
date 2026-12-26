export async function run(input) {
  const ids = /** @type {string[]} */ (input.map(String));
  for (const id of ids) {
    const user = await prisma.user.findUnique({ where: { id } });
    use(user);
  }
}
