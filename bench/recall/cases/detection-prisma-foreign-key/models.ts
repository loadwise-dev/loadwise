// Both tables reference the same author. Only the replies table has a covering index.
declare function model(name: string, fields: object): unknown;

export const models = {
  Post: model('Post', {}), // expect: index-missing-foreign-key
  Reply: model('Reply', {}), // clean: index-missing-foreign-key
};
