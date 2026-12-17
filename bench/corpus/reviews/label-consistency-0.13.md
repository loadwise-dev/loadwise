# Label consistency review for 0.13

The 17 original corpus labels and the newer labels (PeerTube, umami, dub, ghostfolio, trigger.dev, typebot.io, postiz-app, ToolJet) disagreed on the same code patterns. This review sets one policy per pattern, based on each rule's documented intent and on whether a maintainer would reasonably act. Every matching label now follows it, in both directions.

## 1. throw-non-error: thrown object literals

Policy: a thrown object literal is fp when it is a deliberate error contract and the code that catches it reads its fields, such as status, message or activities. Thrown strings and templates, and literals that only reach generic logging, stay tp.

| Repo     | File:line                                   | Old → new | Reason                                                                                                                               |
| -------- | ------------------------------------------- | --------- | ------------------------------------------------------------------------------------------------------------------------------------ |
| directus | packages/storage-driver-s3/src/index.ts:404 | tp → fp   | `{status_code, body}` is the tus error shape; tus/data-store.ts:224 checks `status_code` and rethrows it for the tus server to send. |
| Ghost    | apps/activitypub/src/api/activitypub.ts:938 | tp → fp   | Matches the file's `ApiError` type; new-note-modal.tsx:244 reads `statusCode` to choose the toast.                                   |

Unchanged and consistent: ghostfolio import-activities.service.ts ×4 (fp), postiz mastodon.provider.ts:230 (fp), the string and template throws in Ghost, ToolJet, cal.com, immich and umami (tp).

## 2. http-call-without-timeout: browser fetches, uploads and serverless routes

Policy: a browser-side fetch is fp, because a stalled request holds no server resources. An upload whose body is a user file of arbitrary size is fp, because a fixed overall deadline would abort legitimate slow uploads. A server-side call is tp even on a serverless platform, because the platform limit kills the request instead of giving it a handled deadline.

| Repo    | File:line                                                  | Old → new | Reason                                                                              |
| ------- | ---------------------------------------------------------- | --------- | ----------------------------------------------------------------------------------- |
| Ghost   | apps/portal/src/data-attributes.js:560                     | tp → fp   | Browser fetch in the Portal script.                                                 |
| cal.com | packages/embeds/embed-core/src/lib/utils.ts:153            | tp → fp   | embed-core runs in the visitor's browser.                                           |
| immich  | web/src/lib/utils/license-utils.ts:25                      | tp → fp   | Browser fetch in the SvelteKit web app.                                             |
| immich  | packages/cli/src/commands/asset.ts:434                     | tp → fp   | Uploads a whole photo or video; same as the typebot and medusa upload fps.          |
| dub     | apps/web/app/(ee)/api/cron/disposable-emails/route.ts:15   | fp → tp   | Server fetch; a hang kills the cron before allSettled can handle it.                |
| dub     | apps/web/app/api/misc/check-favicon/route.ts:18            | fp → tp   | Server fetch; a hang skips the catch fallback.                                      |
| dub     | apps/web/lib/api/domains/configure-vercel-nameservers.ts:7 | fp → tp   | Same Vercel API call shape as typebot handleVerifyCustomDomain.ts:78 and :110 (tp). |

Unchanged and consistent: PeerTube peertube-plugin.ts:522 and stats-card.ts:269, umami fetch.ts:24 and store/version.ts:20, typebot uploadFileWithPresignedPostData.ts:31, and the older browser fps in Ghost, documenso, formbricks and medusa (all fp).

## 3. secret-compared-non-constant-time: link and share passwords

Policy: a stored access password compared with `===` or `!==` against request input is tp, whether the password is user-chosen or not. The rule names passwords explicitly, and remote timing is equally hard to exploit for the CRON key comparisons already labelled tp.

| Repo | File:line                                                        | Old → new | Reason                                                                                 |
| ---- | ---------------------------------------------------------------- | --------- | -------------------------------------------------------------------------------------- |
| dub  | apps/web/app/app.dub.co/(share)/share/[dashboardId]/action.ts:18 | fp → tp   | Same pattern as immich shared-link.service.ts:42; dub already has `timingSafeCompare`. |
| dub  | apps/web/app/password/[linkId]/action.ts:23                      | fp → tp   | Same pattern as immich.                                                                |
| dub  | apps/web/lib/middleware/link.ts:209                              | fp → tp   | Same pattern as immich; runs on every protected link request.                          |

Unchanged and consistent: immich shared-link.service.ts:42 (tp). The trigger.dev fps compare values for change detection, not authentication.

## 4. frontend-navigation-without-link: signed-in app navigation

Policy: navigation to a signed-in app route, including a "Go to dashboard" button to `/`, is fp. The rule exists so crawlers can discover pages, and its doc keeps signed-in targets behind `--include-contextual` because crawlers never reach them.

| Repo       | File:line                                                           | Old → new | Reason                                                                                          |
| ---------- | ------------------------------------------------------------------- | --------- | ----------------------------------------------------------------------------------------------- |
| formbricks | apps/web/app/error.tsx:58                                           | tp → fp   | Same "Go to dashboard" `window.location.href = "/"` as postiz delete-account.link.tsx:181 (fp). |
| cal.com    | apps/web/modules/event-types/views/event-types-listing-view.tsx:688 | tp → fp   | Edit item in the signed-in event types list.                                                    |
| cal.com    | apps/web/modules/event-types/views/event-types-listing-view.tsx:802 | tp → fp   | Second Edit item in the same signed-in list.                                                    |

Unchanged and consistent: dub ×3, postiz ×3, ToolJet AppsSelect.jsx:65 and the cal.com platform examples (all fp).

## 5. Other contradictions

The serverless-route split in topic 2 (dub fp against typebot, documenso and cal.com tp) was found while reading those labels and is fixed above. No other contradictions were found in these four rules. One borderline case was left alone: novu playground/nextjs/src/lib/slack-dm-endpoint-connect.ts:60 is tp although it is in a playground. Its comments present it as a reference server helper for users to copy, unlike the cal.com platform example pages.

## 6. dockerfile-runs-as-root: official nginx images

Policy: an image built on the official `nginx` image with no `USER` is tp. Its master process stays root inside the container, and `nginxinc/nginx-unprivileged` is the non-root variant. Official postgres, mysql, mariadb, mongo and redis images stay fp, because their entrypoints drop to the service account with `gosu`. The blind holdout labelled excalidraw `Dockerfile:26` and vue-vben-admin `scripts/deploy/Dockerfile:23` tp independently.

| Repo     | File:line                                    | Old → new | Reason                                                              |
| -------- | -------------------------------------------- | --------- | ------------------------------------------------------------------- |
| PeerTube | support/docker/production/Dockerfile.nginx:1 | fp → tp   | Official nginx image with no USER; the master process runs as root. |
