// Settings a Vue storefront reads at startup.
export const apiUrl = import.meta.env.API_URL; // expect: vite-env-missing-prefix
export const publicApiUrl = import.meta.env.VITE_API_URL; // clean: vite-env-missing-prefix
export const isProduction = import.meta.env.PROD; // clean: vite-env-missing-prefix
const { SEARCH_INDEX } = import.meta.env; // expect: vite-env-missing-prefix
export const searchIndex = SEARCH_INDEX;
export const stripeSecret = import.meta.env.VITE_STRIPE_SECRET_KEY; // expect: client-env-secret-exposed
export const stripePublishable = import.meta.env.VITE_STRIPE_PUBLISHABLE_KEY; // clean: client-env-secret-exposed
