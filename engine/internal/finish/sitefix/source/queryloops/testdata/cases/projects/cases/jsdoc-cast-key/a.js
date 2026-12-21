export async function run(items) {
  for (const item of items) {
    const user = await prisma.user.findUnique({ where: { id: /** @type {string} */ (item.id) } });
    use(user);
  }
}
