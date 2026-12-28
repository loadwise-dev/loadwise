export async function run(ids) {
  for (const id of ids) {
    const user = /** @type {any} */ (await prisma.user.findUnique({ where: { id } }));
    use(user);
  }
}
