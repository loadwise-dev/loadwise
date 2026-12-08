import { Text } from 'react-native';

const apiUrl = process.env.API_URL; // expect: expo-env-missing-prefix
const publicApiUrl = process.env.EXPO_PUBLIC_API_URL; // clean: expo-env-missing-prefix
const platform = process.env.EXPO_OS; // clean: expo-env-missing-prefix

export default function Home() {
  return <Text>{`${apiUrl ?? publicApiUrl} on ${platform}`}</Text>;
}
