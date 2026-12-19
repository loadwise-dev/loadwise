declare class Pipeline {
  get(key: string): this;
  set(key: string, value: string): this;
  hset(key: string, field: string, value: string): this;
  exec(): Promise<unknown[]>;
}
declare class Redis {
  get(key: string): Promise<string | null>;
  hget(key: string, field: string): Promise<string | null>;
  set(key: string, value: string): Promise<string>;
  hset(key: string, field: string, value: string): Promise<number>;
  watch(...keys: string[]): Promise<string>;
  unwatch(): Promise<string>;
  multi(): Pipeline;
  pipeline(): Pipeline;
}
export default Redis;
