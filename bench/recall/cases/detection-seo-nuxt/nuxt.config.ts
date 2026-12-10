// Site config whose robots meta tag hides every route, and a route rule kept to the admin area.
const isStaging = process.env.NUXT_ENV === 'staging';

export default defineNuxtConfig({
  app: {
    head: {
      meta: [
        { name: 'robots', content: 'noindex, nofollow' }, // expect: nuxt-sitewide-noindex
        { name: 'viewport', content: 'width=device-width, initial-scale=1' },
      ],
    },
  },
  routeRules: {
    '/admin/**': { robots: false }, // clean: nuxt-sitewide-noindex
  },
  site: { indexable: !isStaging }, // clean: nuxt-sitewide-noindex
});
