export function run() {
  return users.find({
    where: { id: 1 },
  });
}
