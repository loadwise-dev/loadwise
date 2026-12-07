---
id: frontend-storage-secret-token
title: frontend-storage-secret-token
description: "A token, JWT, password or API key is stored in web storage or React Native AsyncStorage, where scripts or device backups can read it."
checker: security
group: "Rules"
impact: medium
fixable: manual
---

## What it flags

A token, JWT, password or API key is stored in web storage or React Native AsyncStorage, where scripts or device backups can read it.

Bracket calls with a literal method name, such as `localStorage['setItem'](...)`, are read like dot calls.

React Native: `AsyncStorage.setItem(key, value)` with the default import of `@react-native-async-storage/async-storage` is reported under the same key rules, because AsyncStorage keeps values unencrypted on the device. Keep credentials in the platform keystore with `expo-secure-store` or `react-native-keychain`. Not covered: `multiSet`, `localforage` and other storage wrappers, whose keys are not read.

## Configuration

Set the rule to `"off"` in `loadwise.config.json` to drop its findings:

```json
{
  "rules": { "frontend-storage-secret-token": "off" }
}
```
