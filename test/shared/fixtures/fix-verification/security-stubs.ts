// Minimal declaration packages for the security samples. Each entry is a path under a sample project and its contents.
export const securityStubs = {
  express: {
    'node_modules/express/index.d.ts': [
      'export interface Request { body: any; query: Record<string, string>; params: Record<string, string>;',
      '  headers: Record<string, string>; user?: { id: string }; get(name: string): string | undefined }',
      'export interface Response { send(body: unknown): Response; redirect(url: string): void }',
      'export interface Router { get(path: string, ...handlers: ((req: Request, res: Response) => unknown)[]): Router;',
      '  post(path: string, ...handlers: ((req: Request, res: Response) => unknown)[]): Router }',
      'export function Router(): Router;',
      'declare function express(): Router; export default express;',
    ].join('\n'),
  },
  nest: {
    'node_modules/@nestjs/common/index.d.ts': [
      'export declare function Controller(path?: string): ClassDecorator;',
      'export declare function Get(path?: string): MethodDecorator;',
      'export declare function Post(path?: string): MethodDecorator;',
      'export declare function Body(property?: string, ...pipes: unknown[]): ParameterDecorator;',
      'export declare function Query(property?: string, ...pipes: unknown[]): ParameterDecorator;',
      'export declare function Param(property?: string, ...pipes: unknown[]): ParameterDecorator;',
      'export declare function Headers(property?: string): ParameterDecorator;',
      'export declare function Req(): ParameterDecorator;',
      'export declare function UploadedFile(): ParameterDecorator;',
      'export declare function UsePipes(...pipes: unknown[]): MethodDecorator & ClassDecorator;',
      'export declare class ParseIntPipe {}',
      'export declare class ParseFloatPipe {}',
      'export declare class ParseBoolPipe {}',
      'export declare class ParseUUIDPipe {}',
      'export declare class ParseEnumPipe { constructor(type: object) }',
      'export declare class ValidationPipe { constructor(options?: object) }',
    ].join('\n'),
    'node_modules/@nestjs/mapped-types/index.d.ts':
      'export declare function PartialType<T>(type: new () => T): new () => Partial<T>;',
  },
};
