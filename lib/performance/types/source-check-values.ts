// The flags of a source check once parsed; `default`s in sourceCheckOptions make the lists and
// `fail-on` always present.
export interface SourceCheckValues {
  project?: string;
  workspace: string[];
  policy?: string;
  'loadwise-config'?: string;
  'fail-on': string;
  'include-contextual': boolean;
  json?: boolean;
  format?: string;
  watch?: boolean;
  engine?: string;
  ignore: string[];
  'min-impact'?: string;
  schema?: string;
  yes?: boolean;
  only: string[];
  comments?: boolean;
  'no-comments'?: boolean;
  'no-format'?: boolean;
  staged?: boolean;
  'changed-since'?: string;
  online?: boolean;
}
