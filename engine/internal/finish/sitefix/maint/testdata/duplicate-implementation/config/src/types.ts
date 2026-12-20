export interface Field {
  key: string;
  transform?: (value: unknown) => unknown;
}
export interface Column {
  fields: Field[];
}
