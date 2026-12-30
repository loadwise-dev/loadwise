import sharp from 'sharp';

export async function fetchCatalog(url: string, enabled: boolean) {
  const response = await fetch(url); // expect: await-before-early-exit
  if (!enabled) return null;
  return response.json();
}

export async function fetchAvailableCatalog(url: string) {
  const response = await fetch(url); // clean: await-before-early-exit
  if (!response.ok) return null;
  return response.json();
}

declare const app: {
  post(url: string, route: (req: { body: Uint8Array }, res: { send(image: Uint8Array): void }) => Promise<void>): void;
};

app.post('/thumbnail', async (req, res) => {
  const image = await sharp(req.body).resize(128, 128).toBuffer(); // expect: heavy-media-in-request-handler
  res.send(image);
});

export async function renderInWorker(bytes: Uint8Array) {
  return sharp(bytes).resize(128, 128).toBuffer(); // clean: heavy-media-in-request-handler
}

interface ResolverContext {
  db: { item: { findMany(query: object): Promise<unknown[]> } };
  loaders: { itemsByOrder: { load(orderId: string): Promise<unknown[]> } };
}

export const resolvers = {
  Order: {
    items: async (order: { id: string }, _args: unknown, ctx: ResolverContext) => {
      return ctx.db.item.findMany({ where: { orderId: order.id } }); // expect: graphql-n-plus-one-resolver
    },
    batchedItems: async (order: { id: string }, _args: unknown, ctx: ResolverContext) => {
      return ctx.loaders.itemsByOrder.load(order.id); // clean: graphql-n-plus-one-resolver
    },
  },
  Query: {
    items: async (_parent: unknown, _args: unknown, ctx: ResolverContext) => {
      return ctx.db.item.findMany({}); // clean: graphql-n-plus-one-resolver
    },
  },
};
