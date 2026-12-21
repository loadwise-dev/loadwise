export async function run(users: Set<User>) {
  for (const user of users) {
    await expo.sendPushNotificationsAsync([{ to: user.token, body: 'x' }]);
  }
}
