export async function run() {
  return (/** @type {any[]} */ (await prisma.user.findMany())).filter((user) => user.age === 3);
}
