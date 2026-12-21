export async function run(pairs: [string, string][]) {
  for (const [kind, id = 'x'] of pairs) {
    const user = await prisma.user.findUnique({ where: { id } });
    use(user, kind);
  }
}
