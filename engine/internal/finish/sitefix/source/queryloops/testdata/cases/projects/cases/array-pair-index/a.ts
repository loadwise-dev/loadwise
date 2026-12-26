export async function run(ids: string[]) {
  for (const [index, id] of ids.entries()) {
    const user = await prisma.user.findUnique({ where: { id } });
    use(user, index);
  }
}
