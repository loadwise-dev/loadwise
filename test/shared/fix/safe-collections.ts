// These receipt and batch tests need three safe edits in one file. The packaged slow.ts also exercises a Map
// rewrite that must stay pending until a reviewer checks for changes to the lookup array.
export const safeCollections = `type Order = { customerId: number; regionId: number; name: string };

export function visibleNames(orders: Order[], request: { body: { allowed: number[]; regions: number[] } }) {
  const allowed = request.body.allowed;
  const regions = request.body.regions;
  const visible = orders.filter(order => allowed.includes(order.customerId));
  const local = visible.filter(order => regions.includes(order.regionId));
  return local.reduce<string[]>((labels, order) => [...labels, order.name], []);
}
`;
