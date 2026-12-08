// React Native search screens. Positives start a request from a TextInput change handler, so every
// keystroke sends one; negatives debounce, wait for submit, or only store the text.
import { useState } from 'react';
import { Text, TextInput, View } from 'react-native';

declare function debounce<T extends (...args: never[]) => unknown>(callback: T, wait: number): T;

const searchLater = debounce((query: string) => fetch(`https://api.example.com/search?q=${query}`), 300);

export function SearchScreen() {
  const [query, setQuery] = useState('');
  return (
    <View>
      {/* expect-next: react-unthrottled-input-fetch */}
      <TextInput onChangeText={(text) => fetch(`https://api.example.com/suggest?q=${text}`)} />

      {/* expect-next: react-unthrottled-input-fetch */}
      <TextInput onChange={() => fetch('https://api.example.com/typing', { method: 'POST' })} />

      {/* clean-next: react-unthrottled-input-fetch */}
      <TextInput onChangeText={(text) => searchLater(text)} />

      <TextInput
        onChangeText={setQuery}
        // clean-next: react-unthrottled-input-fetch
        onSubmitEditing={() => fetch(`https://api.example.com/search?q=${query}`)}
      />
      <Text>{query}</Text>
    </View>
  );
}
