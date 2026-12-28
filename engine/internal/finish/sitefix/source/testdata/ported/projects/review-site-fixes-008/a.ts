declare function a(): Promise<number>;
declare function b(): Promise<number>;
declare function wrap(value: object): object;
export const build = async () => wrap({ x: await a(), y: await b() });