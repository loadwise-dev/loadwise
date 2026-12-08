declare function defineAppConfig<Config>(config: Config): Config;

export default defineAppConfig({
  title: 'Storefront',
  searchAdminPassword: 'changeme', // expect: client-env-secret-exposed
  password: { minLength: 12 }, // clean: client-env-secret-exposed
});
