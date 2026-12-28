import { debounce, throttle } from 'lodash-es';

export const debounced = debounce(() => {}, 100);
export const throttled = throttle(() => {}, 100);
