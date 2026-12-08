declare function defineNuxtConfig<Config>(config: Config): Config;

export default defineNuxtConfig({
  runtimeConfig: {
    stripeSecretKey: '', // clean: client-env-secret-exposed
    public: {
      apiBase: '/api',
      mailerApiSecret: '', // expect: client-env-secret-exposed
      stripePublishableKey: '', // clean: client-env-secret-exposed
    },
  },
});
