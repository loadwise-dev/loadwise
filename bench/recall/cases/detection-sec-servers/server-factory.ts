export function buildServer() {
  return { listen: async (options: { port: number }) => options.port };
}
