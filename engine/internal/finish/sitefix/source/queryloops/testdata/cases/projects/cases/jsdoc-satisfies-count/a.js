export async function run() {
  /** @satisfies {number} */
  const total = (await prisma.post.findMany()).length;
  return total;
}
