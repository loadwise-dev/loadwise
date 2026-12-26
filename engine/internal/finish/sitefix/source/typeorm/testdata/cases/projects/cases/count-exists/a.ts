export async function run() {
  return !(0 < (await prisma.user.count({ where: { live: true }, })));
}
