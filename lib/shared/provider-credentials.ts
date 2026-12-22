// The fixed start of every provider token format.
const tokenMarkers = [
  'phx_', // PostHog personal API key
  'phs_', // PostHog project secret key
  'pypi-AgEIcHlwaS5vcmc', // PyPI API token
  'AKIA', // AWS access key id
  'ASIA', // AWS temporary access key id
  'gh[pousr]_', // GitHub token
  'github_pat_', // GitHub token
  'xox[baprs]-', // Slack token
  'sk_live_', // Stripe live secret key
  'rk_live_', // Stripe restricted live key
  'AIza', // Google API key
  'SG\\.', // SendGrid API key
  'glpat-', // GitLab personal access token
  'whsec_', // Stripe webhook signing secret
  'npm_', // npm access token
  'sk-proj-', // OpenAI project API key
  'sk-', // OpenAI API key
  'SK', // Twilio API key
  'sk-ant-', // Anthropic API key
];

export const providerCredentialMarker = new RegExp(tokenMarkers.join('|'));
