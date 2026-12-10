import { Text } from 'react-native';

const stripeSecret = process.env['EXPO_PUBLIC_STRIPE_SECRET_KEY']; // expect: client-env-secret-exposed
const featureFlag = process.env.EXPO_FEATURE_FLAG; // expect: expo-env-missing-prefix
const { EXPO_PUBLIC_API_URL } = process.env; // expect: expo-env-missing-prefix
const routerRoot = process.env.EXPO_ROUTER_APP_ROOT; // clean: expo-env-missing-prefix

export default function Settings() {
  return <Text>{[stripeSecret, featureFlag, EXPO_PUBLIC_API_URL, routerRoot].join(' ')}</Text>;
}
