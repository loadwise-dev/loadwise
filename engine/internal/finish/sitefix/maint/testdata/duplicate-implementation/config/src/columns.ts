import type { Column } from './types';

export const other = 1;

const columns: Column = {
  fields: [
    { key: 'discountStartDate', transform: (value) => {
      return value;
    } },
    { key: 'discountEndDate', transform: (value) => {
      return value;
    } },
  ],
};

export default columns;
