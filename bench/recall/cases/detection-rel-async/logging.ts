// Webhook delivery logged through pino. Positives lose the error's stack; negatives keep it.
import pino from 'pino';

const webhookLog = pino();

async function deliver(url: string): Promise<void> {
  const response = await fetch(url, { method: 'POST', signal: AbortSignal.timeout(5000) });
  if (!response.ok) throw new Error(`Delivery failed with ${response.status}`);
}

export async function deliverWebhook(url: string): Promise<boolean> {
  try {
    await deliver(url);
    return true;
  } catch (error) {
    webhookLog.error('webhook delivery failed', error); // expect: error-logged-without-stack
    return false;
  }
}

export async function deliverWebhookOnce(url: string): Promise<boolean> {
  try {
    await deliver(url);
    return true;
  } catch (error) {
    webhookLog.error(error.message); // expect: error-logged-without-stack
    return false;
  }
}

export async function deliverWebhookLogged(url: string): Promise<boolean> {
  try {
    await deliver(url);
    return true;
  } catch (error) {
    webhookLog.error({ err: error }, 'webhook delivery failed'); // clean: error-logged-without-stack
    return false;
  }
}
