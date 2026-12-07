// Sign-in redirects for the SvelteKit and h3 parts of the file-sharing service.
import { redirect } from '@sveltejs/kit';
import type { RequestEvent } from '@sveltejs/kit';
import { defineEventHandler, getQuery, sendRedirect } from 'h3';

export async function GET({ url }: RequestEvent) {
  redirect(303, url.searchParams.get('next') ?? '/'); // expect: open-redirect
}

export async function POST({ url }: RequestEvent) {
  redirect(303, '/files/' + encodeURIComponent(url.searchParams.get('id') ?? '')); // clean: open-redirect
}

export const signedIn = defineEventHandler((event) => sendRedirect(event, String(getQuery(event).next))); // expect: open-redirect

export const signedOut = defineEventHandler((event) => sendRedirect(event, '/files?from=' + getQuery(event).id)); // clean: open-redirect
