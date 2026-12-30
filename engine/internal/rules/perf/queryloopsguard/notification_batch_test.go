package queryloopsguard

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestExpoNotificationChunks(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/expo-server-sdk/index.d.ts": `export class Expo {
  chunkPushNotifications(input: string[]): string[][]
  sendPushNotificationsAsync(chunk: string[]): Promise<void>
 }`,
		"notifications.ts": `import {Expo} from 'expo-server-sdk'
 const expo = new Expo()
 class Delivery {
   notifySubscribers(person: string) {
     person.trim()
     return expo.sendPushNotificationsAsync([person])
   }
 }
 const delivery = new Delivery()
 async function send(messages: string[], custom: {chunkPushNotifications(input: string[]): string[][]}) {
   for (const subscriber of messages) await delivery.notifySubscribers(subscriber)
   for (const batch of expo.chunkPushNotifications(messages)) await expo.sendPushNotificationsAsync(batch)
   for (const batch of expo['chunkPushNotifications'](messages)) await expo.sendPushNotificationsAsync(batch)
   for (const batch of (expo.chunkPushNotifications)(messages)) await expo.sendPushNotificationsAsync(batch)
   for (const batch of expo.chunkPushNotifications(messages)) await expo['sendPushNotificationsAsync'](batch)
   const chunks=expo.chunkPushNotifications(messages)
   for (const group of chunks) await expo.sendPushNotificationsAsync(group)
   await Promise.all(expo.chunkPushNotifications(messages).map(chunk=>expo.sendPushNotificationsAsync(chunk)))
   for (const message of messages) await expo.sendPushNotificationsAsync([message])
   for (const recipient of messages) await expo['sendPushNotificationsAsync']([recipient])
   const dynamicKey = 'sendPushNotificationsAsync'
   for (const recipient of messages) await expo[dynamicKey]([recipient])
   for (const packet of expo.chunkPushNotifications(messages)) await expo.sendPushNotificationsAsync([packet[0]])
   for (const opaque of custom.chunkPushNotifications(messages)) await expo.sendPushNotificationsAsync(opaque)
   const altered = expo.chunkPushNotifications(messages)
   altered.push([messages[0]])
   for (const item of altered) await expo.sendPushNotificationsAsync(item)
   for (let current of chunks) {
     current = [current[0]]
     await expo.sendPushNotificationsAsync(current)
   }
   for (const part of chunks) {
     part.splice(1)
     await expo.sendPushNotificationsAsync(part)
   }
   for (const original of chunks) {
     if (original.length) {
       const original = messages
       await expo.sendPushNotificationsAsync(original)
     }
   }
   chunks.reduce((carry, next) => { expo.sendPushNotificationsAsync(carry); return next }, [])
   const source = expo.chunkPushNotifications(messages)
   const copy = source
   copy.push([messages[0]])
   for (const changed of source) await expo.sendPushNotificationsAsync(changed)
   for (const aliased of chunks) {
     const reference = aliased
     reference.splice(1)
     await expo.sendPushNotificationsAsync(aliased)
   }
 }`,
	})
	file := project.File(t, "notifications.ts")
	context := &model.PerformanceRuleContext{
		Context:    rule.NewContext(project.Engine.Scan, project.Engine, file, "performance"),
		IsRepeated: func(call *ast.Node) bool { return collections.IsRepeated(call, project.Checker) },
	}
	var got []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		call := tsx.Parent(tsx.Parent(report.Node))
		got = append(got, testprogram.Text(file, tsx.Arguments(call)[0]))
	}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			NotificationLoopsCheck(node, context)
		}
	})
	if want := []string{"subscriber", "[message]", "[recipient]", "[packet[0]]", "opaque", "item", "current", "part", "original", "carry", "changed", "aliased"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
