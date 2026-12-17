# HTTP API

Base path: `/api/v1` (except `/healthz`). All responses are JSON. Authenticated routes need the `session_token` cookie obtained by logging in.

## Errors

Every error uses the same shape:

```json
{ "error": { "code": "unauthorized", "message": "Unauthorized" } }
```

Codes in use: `bad_request` (400), `invalid_token` (400; a password-reset or e-mail-verification token that is unknown, expired or already used), `unauthorized` (401), `forbidden` (403), `not_found` (404; also returned for unknown routes), `method_not_allowed` (405), `conflict` (409), `rate_limited` (429), `internal_error` (500; also returned if a handler panics), `upstream_error` (502), `unhealthy` (503), `service_unavailable` (503; a flow the server cannot run, e.g. password reset or verification resend without a configured mailer). Request bodies must be JSON and are limited to 1 MiB.

## Rate limits

Limits are in memory and per server process (several instances multiply them), and are tuned with the environment variables in `docs/DEVELOPMENT.md`. A request over a limit gets `429` with code `rate_limited` and a `Retry-After` header (whole seconds until the next request would be allowed), except the stream cap: a slot frees whenever one of your streams closes. The sign-in lockout has its own `Retry-After` too: whole seconds until the failure window lapses.

| What | Counted per | Default |
|---|---|---|
| Sign-in routes (`/auth/google/login`, `/auth/google/callback`, `/auth/login`, `/auth/register`, `/auth/logout`, `/auth/password-reset`, `/auth/password-reset/confirm`, `/auth/verify-email`), one shared budget | client IP | 30 / minute |
| Every authenticated route, charged *before* the session is looked up, so floods of missing or bad cookies cost something (a high ceiling meant for abuse, not for normal use behind a shared address) | client IP | 1200 / minute |
| Every authenticated route, counted after the session is validated | user | 600 / minute |
| Sending a friend request (`POST /friends`) | user | 30 / hour |
| Sending a list invitation (`POST /watchlists/:id/collaborators`) | user | 60 / hour |
| Failed sign-in attempts (`POST /auth/login`): once the count reaches the limit inside a one-hour window from the first failure, the identifier is locked — even the right password then answers `429` until the window lapses. Keyed by the identifier as typed, never by the resolved account, so a lockout cannot reveal which accounts exist | identifier | off (`RATE_LIMIT_LOGIN_PER_ACCOUNT_PER_HOUR`, e.g. `5` / hour) |
| Verification e-mail resend (`POST /me/verify-email`): the client-IP budget is checked first, then the account's | client IP, then user | 10 / hour per IP; 3 / hour per user |
| Open live-update streams (`GET /watchlists/:id/events`): a further stream gets `429` until one closes | user | 10 at a time |

The client IP is the TCP peer unless the request comes through a proxy listed in `TRUSTED_PROXIES`, in which case the address in `X-Forwarded-For` is used (`X-Real-IP` is never believed). IPv6 clients are counted per /64. A limiter remembers at most 100,000 clients; beyond that new ones are let through untracked until idle entries are swept.

## Endpoints

| Method | Path | Auth | Description |
|---|---|---|---|
| GET | `/healthz` | no | Liveness + database ping. `200 {"status":"ok"}` or `503` |
| POST | `/api/v1/auth/register` | no | Creates a local account. Body `{"email", "username", "display_name"?, "password"}`. `username` follows the same 3-32 character rule as `PATCH /me`; `display_name` defaults to the username; `password` is 12 characters minimum (72 bytes maximum, bcrypt's limit). Registration is open, so it shares the sign-in rate limit. Sets the `session_token` cookie and returns the user as `GET /me` does (`201`). A taken e-mail or username is `409`, an invalid field `400`. With a mailer configured, registration also e-mails a verification link; delivery never changes the reply |
| POST | `/api/v1/auth/login` | no | Body `{"identifier", "password"}`, where `identifier` is an e-mail address or a username (any case). Sets the `session_token` cookie and returns the user (`200`). Every failure — unknown identifier, wrong password, or an account that only signs in through Google — is the same `401 unauthorized` with `"Incorrect e-mail, username or password"`, so the response cannot be used to discover which accounts exist. With `RATE_LIMIT_LOGIN_PER_ACCOUNT_PER_HOUR` set, repeated failures lock the identifier: further attempts answer `429 rate_limited` with `Retry-After` until the hour has passed, for unknown and known identifiers alike |
| GET | `/api/v1/auth/google/login` | no | Starts Google OAuth; sets `oauth_state` cookie and redirects to Google |
| GET | `/api/v1/auth/google/callback` | no | Completes login; sets `session_token` cookie and redirects to `/`. A Google identity with a Google-verified address joins an existing local password account that proved the same address here; it never takes one over, and an unverified local account with the same address keeps its password sign-in |
| POST | `/api/v1/auth/logout` | no | Revokes the session and clears the cookie |
| POST | `/api/v1/auth/password-reset` | no | Body `{"email"}`. E-mails a single-use reset link (valid one hour) to a local account. Every reply is the same `200 {"message": "If an account exists for that address, a reset link is on its way."}` — unknown address, a still-valid link (at most one e-mail per hour per account) and a failed send all answer identically, so the endpoint cannot enumerate accounts. `503 service_unavailable` when no mailer is configured. Shares the sign-in rate limit |
| POST | `/api/v1/auth/password-reset/confirm` | no | Body `{"token", "password"}`, the token taken from the e-mailed link. Single use; `password` follows the registration rule (a weak password leaves the token usable). An unknown, expired or already-used token is `400 invalid_token` whatever the reason. Success (`200`) sets the new password and revokes every session of the account |
| POST | `/api/v1/auth/verify-email` | no | Body `{"token"}`, the token from the e-mailed verification link (valid 24 hours). Consumes the link and marks the account's e-mail verified (`200 {"message": ...}`). Unknown, expired, already-used or wrong-kind (password-reset) tokens are `400 invalid_token` whatever the reason. Shares the sign-in rate limit, since the link may be opened on a device without the app session |
| POST | `/api/v1/me/verify-email` | yes | E-mails a fresh verification link to the signed-in account's address, retiring the previous unused one. `503 service_unavailable` without a configured mailer; `502 upstream_error` when the send fails. Budgeted per client IP and per account (see Rate limits) |
| GET | `/api/v1/me` | yes | The current user, including their own e-mail address, `is_email_verified` and `has_password` (whether a local password is set; Google-only accounts report `false`) |
| POST | `/api/v1/me/password` | yes | Sets a local password, or changes it. Body `{"new_password", "current_password"?}`; `new_password` follows the registration rule (12 characters minimum, 72 bytes maximum). `current_password` is required only when a password is already set (`400` if it is missing or wrong). `204`. Passwords are stored as bcrypt (cost 12) hashes and are never returned |
| PATCH | `/api/v1/me` | yes | Body with `display_name` and/or `username`. `display_name`: 1-50 characters, no control characters. `username`: 3-32 characters of `a-z`, `0-9`, `.`, `_`, `-` (upper case is lower-cased; no `@`, so it can never look like an e-mail address). Any invalid field rejects the whole request (`400`); a taken username is `409`. Returns the updated user. New accounts start with their Google e-mail as the username, which stays valid until changed |
| DELETE | `/api/v1/me` | yes | Permanently deletes the account. Body `{"confirm": "<your username or e-mail>"}` (any case), otherwise `400` and nothing is deleted. Removes your lists (with their items and members), memberships, reviews, watch progress, friendships, notifications to you and about you, sessions, e-mail tokens and the Google link, and clears the session cookie. Items you added to other people's lists stay, attributed to the list's owner. The e-mail address is freed, so the same Google account can sign up again as a new, empty account. `204` |
| GET | `/api/v1/search?q=&page=` | yes | Search movies and TV shows on TMDB (people are filtered out). Empty `q` returns no results. `page` ≥ 1 |
| GET | `/api/v1/popular?kind=&page=` | yes | TMDB's popular list for `kind`, which must be `movie` or `show` (`400` otherwise), in the search-result shape. `page` ≥ 1 |
| GET | `/api/v1/movies/:tmdb_id` | yes | A movie by TMDB ID, with genres and top-billed actors |
| GET | `/api/v1/shows/:tmdb_id` | yes | A show by TMDB ID, with genres and season summaries |
| GET | `/api/v1/shows/:tmdb_id/seasons/:season` | yes | One season of a show with its episodes (`season` 0 = specials) |
| GET | `/api/v1/movies/:tmdb_id/recommendations`, `/api/v1/shows/:tmdb_id/recommendations?page=` | yes | TMDB's recommended titles for that title, in the search-result shape. `404` when TMDB does not know the title |

### Catalog behavior

- Titles are fetched from TMDB on first request and stored locally; later requests are served from the database. A stored title older than 24 hours is refreshed, and if TMDB is unreachable the stored copy is served instead.
- The returned `id` is the internal ID used by watchlists and reviews; `tmdb_id` is the TMDB ID used in these URLs.
- Both movies and shows are addressed by TMDB ID in URLs (`tmdb_id`). Shows also carry a `tvdb_id`, read from TMDB's external IDs and stored as a unique, optional external key; it is `null` for the few shows TMDB has no TVDB ID for.
- Refreshing a show or season also removes seasons and episodes TMDB no longer lists (an empty TMDB answer removes nothing). A season is served from the stored copy if TMDB is unreachable.
- Concurrent requests for the same title are serialized per process, so a title is fetched and stored once.
- TMDB lookup failures: `404 not_found` when TMDB has no such title, `502 upstream_error` for any other TMDB problem.

### Watchlists

A watchlist holds either movies or shows (`type`). Roles: **owner** (the creator), **editor** (can change items) and **viewer** (read-only); see Collaboration below for how people get those roles. A user with no role on a list gets `404` for every route, so the existence of a private list is never revealed. A role that is too weak for the operation gets `403`.

`privacy` controls who else can read a list: `private` (only the owner and accepted collaborators), `shared` (additionally anyone signed in who has the share link) and `public` (any signed-in user can open it by ID or link, read-only). Public lists are not added to other people's own list of lists.

| Method | Path | Who | Description |
|---|---|---|---|
| POST | `/api/v1/watchlists` | any user | Create. Body `{title, description?, privacy?, type}`; `privacy` is `private` (default), `shared` or `public`; `type` is `movie` or `show`. `201` with the list |
| GET | `/api/v1/watchlists?page=&per_page=` | any user | `{watchlists, page, per_page, total}`: lists you own or collaborate on, newest first, each with your `role` and `item_count`. 20 per page by default, at most 100 |
| GET | `/api/v1/watchlists/:id` | any role | The list with its `items` in order, each with the full `movie` or `show`. `share_token` is only included for the owner |
| PATCH | `/api/v1/watchlists/:id` | owner | Body with any of `title`, `description`, `privacy` |
| DELETE | `/api/v1/watchlists/:id` | owner | Deletes the list with its items and collaborators. `204` |
| POST | `/api/v1/watchlists/:id/items` | owner, editor | Body `{tmdb_id, notes?}`. The title is fetched from TMDB if needed and appended. `201` with the item; `409 conflict` if already on the list; `404` if TMDB has no such title |
| PATCH | `/api/v1/watchlists/:id/items/:item_id` | owner, editor | Body `{notes}` |
| DELETE | `/api/v1/watchlists/:id/items/:item_id` | owner, editor | Removes the item and closes the gap in positions. `204` |
| PUT | `/api/v1/watchlists/:id/items/order` | owner, editor | Body `{item_ids:[...]}` listing **every** item exactly once in the new order, else `400`. `204` |
| GET | `/api/v1/watchlists/export` | any user | `{"version":1,"watchlists":[...]}`: every list you **own** (not ones you collaborate on), each with its `title`, `description`, `type` and `items` (`{tmdb_id, notes}`) in order |
| POST | `/api/v1/watchlists/import` | any user | Body `{"version", "watchlists":[{title, description?, type, items:[{tmdb_id, notes?}]}]}`; `version` is `0` or `1`, else `400`. Creates **new private lists you own** — existing lists are never touched and nobody is notified. All-or-nothing: an invalid list, a title TMDB does not know, or a storage failure rolls the whole import back (`400` for invalid input, `404`/`502` for title problems). At most 1000 items across all lists; items repeated within a list are kept once and counted as skipped. `200 {"watchlists":[{title, items, skipped}]}`, one entry per imported list |

Limits: title 200 characters, description and notes 2000. New users automatically get the lists "Movies to watch" and "Shows to watch".

### Collaboration and sharing

The owner invites people by username or e-mail (exact match, e-mail case-insensitive) as **editor** or **viewer**. An invitation grants nothing until the invited user accepts it; pending invitations are visible to the owner and to the invitee only. Looking people up this way tells the owner whether an account exists; that is accepted for v1.

| Method | Path | Who | Description |
|---|---|---|---|
| GET | `/api/v1/watchlists/:id/collaborators` | any role | `{owner, members, pending?}`; `pending` invitations are only included for the owner. People appear as `id`, `display_name`, `avatar_url`, never e-mail. On a `public` list this is visible to every signed-in reader |
| POST | `/api/v1/watchlists/:id/collaborators` | owner | Body `{user, role}` (a username or e-mail) or `{user_id, role}` (a user ID, e.g. from the friends list), never both; `role` is `editor` or `viewer`. `201` with the pending member. `404` with "No user found..." for an unknown user, `409` if already invited or already a collaborator, `400` when inviting yourself |
| PATCH | `/api/v1/watchlists/:id/collaborators/:user_id` | owner | Body `{role}`. `204` |
| DELETE | `/api/v1/watchlists/:id/collaborators/:user_id` | owner, or the user themselves | Removes a collaborator or cancels a pending invitation (an owner can remove anyone; a collaborator can only leave). The owner cannot be removed. Removal is permanent, so the person can be invited again. `204` |
| GET | `/api/v1/me/invites` | any user | `{"invites":[...]}`: invitations waiting for you, with the list's title, the role offered and who invited you |
| POST | `/api/v1/invites/:id/accept` | the invitee | `204` |
| POST | `/api/v1/invites/:id/decline` | the invitee | Deletes the invitation. `204` |
| POST | `/api/v1/watchlists/:id/share-token` | owner | Replaces the share token, which disables every existing link. `{"share_token": "..."}` |
| GET | `/api/v1/shared/:token` | any signed-in user | The list behind a share link, read-only (members keep their own role). `404` while the list is `private` or the token is unknown or rotated |

The share token is only shown to the owner (`share_token` on the list). Sharing a link is two steps: set `privacy` to `shared` (or `public`), then send `/shared/<token>` to a friend.

### Friends

A friend request is sent by username/e-mail or by user ID and stays pending until the other person accepts it. Friends appear as `id`, `display_name` and `avatar_url` only. There is one relationship per pair of users: if the person you ask has already asked you, your request just accepts theirs. Declining, cancelling and unfriending are permanent deletions, so either side can ask again later.

| Method | Path | Description |
|---|---|---|
| GET | `/api/v1/friends?page=&per_page=` | `{friends, page, per_page, total}`: your accepted friends, most recent first. 20 per page by default, at most 100 |
| POST | `/api/v1/friends` | Body `{user}` (username or e-mail) or `{user_id}`, not both. `201` with the entry (`status` is `pending`, or `accepted` if it answered their request). `400` for yourself, `404` for an unknown user, `409` if already friends or already asked |
| GET | `/api/v1/friends/requests?page=&per_page=` | `{incoming, outgoing, page, per_page, total}`: pending requests sent to you and by you, newest first. The page is taken from the combined list of pending requests and split into `incoming` and `outgoing`, so one page can hold either or both; `total` counts both |
| POST | `/api/v1/friends/requests/:id/accept` | Only the person it was sent to. `204` |
| POST | `/api/v1/friends/requests/:id/decline` | Only the person it was sent to. `204` |
| DELETE | `/api/v1/friends/:user_id` | Unfriends, cancels a request you sent, or declines one sent to you. `404` if there is no relationship. `204` |

### Notifications

Notifications are created by other actions and are only visible to their recipient. Each has a `type`, a human-readable `message`, a `link_url` for the UI, the `actor` (public profile) and `is_read`. Doing something to yourself never notifies you, and a failure to create a notification never fails the action that caused it. Messages contain user-supplied text such as list titles, so clients must escape them when rendering.

| Event | Recipient | `type` |
|---|---|---|
| Invited to a list | the invitee | `watchlist_invite` |
| Invitation accepted | whoever invited | `invite_accepted` |
| Title added to a list | the owner and accepted collaborators, except the person who added it | `item_added` |
| Friend request sent | the addressee | `friend_request` |
| Friend request accepted | the requester | `friend_accepted` |

| Method | Path | Description |
|---|---|---|
| GET | `/api/v1/me/notifications?unread=&page=&per_page=` | `{notifications, unread_count, page, per_page, total}`, newest first. `unread=true` lists only unread ones (`total` then counts only those); `unread_count` always counts all unread |
| GET | `/api/v1/me/notifications/unread-count` | `{"unread_count": n}`, cheap enough for a badge |
| POST | `/api/v1/me/notifications/:id/read` | `204`; `404` for someone else's or an unknown notification |
| POST | `/api/v1/me/notifications/read-all` | `{"marked": n}` |

### Live updates

`GET /api/v1/watchlists/:id/events` is a [server-sent events](https://developer.mozilla.org/docs/Web/API/Server-sent_events) stream: the browser keeps one connection open per list and is told when something changes, so collaborators see each other's edits without refreshing. Anyone who can read the list may listen (owner, collaborators, and anyone on a `public` list); everyone else gets the usual `404` JSON error and no stream. It uses the same session cookie as the rest of the API, so `new EventSource(url, { withCredentials: true })` works from an allowed CORS origin.

Each message has an `event:` name and a small JSON `data:` payload saying **what changed, never the contents** — fetch the list again to see the new state:

| `event` | Meaning | Extra fields |
|---|---|---|
| `ready` | The stream is open (sent first). Reconnect delay hint: `retry: 5000` | |
| `item_added` | An item was added | `item_id` |
| `item_updated` | An item's notes changed | `item_id` |
| `item_removed` | An item was removed | `item_id` |
| `items_reordered` | The order of the items changed | |
| `list_updated` | Title, description or privacy changed | |
| `members_changed` | An invitation was sent, accepted, declined, or a collaborator's role changed or they were removed | |
| `list_deleted` | The list was deleted; the stream then ends | |
| `resync` | The client read too slowly and some events were dropped. Refetch the list | |

Event payloads (`type`, `list_id`, `actor_id`, `item_id?`, `at`) also carry who did it, so a client can ignore its own changes. Idle streams send a `: ping` comment every 25 seconds.

- **Access is re-checked** whenever an event is delivered and on every heartbeat: a removed member, or everyone but the members once a public list turns private, stops receiving updates and the stream ends. A temporary database error does not end a stream.
- **No replay:** missed events are not stored. After a reconnect, fetch the list again.
- **Per server instance:** events reach only clients connected to the instance that handled the change. Running several instances needs a shared bus (not implemented).
- **Reverse proxies** must not buffer or time out the response (the server sends `X-Accel-Buffering: no` for nginx; also raise `proxy_read_timeout`).
- Streams are closed when the server shuts down.

### Watch progress

Personal tracking, separate from watchlists. `:kind` is `movies` or `shows`; `:tmdb_id` is the TMDB ID.

| Method | Path | Description |
|---|---|---|
| GET | `/api/v1/me/progress?kind=&status=&page=&per_page=` | `{progress, page, per_page, total}`, most recently updated first, each with its `movie` or `show`. The filters are optional; `total` counts everything matching them. Paging as for the other lists (20 per page by default, at most 100) |
| GET | `/api/v1/me/progress/:kind/:tmdb_id` | One record; `404` if not tracked |
| GET | `/api/v1/me/progress/:kind/:tmdb_id/next-episode` | Shows only. `{"next_episode": {season_number, episode_number, title, air_date?}}`: the first stored episode after the last-watched one, or `null` when nothing is stored beyond it. `400` for `kind=movies`; `404` when the show is not tracked |
| PUT | `/api/v1/me/progress/:kind/:tmdb_id` | Create or update. Body `{status, last_season_num?, last_episode_num?}`; `status` is `plan_to_watch`, `watching`, `completed` or `dropped`. Season/episode are for shows only, and an episode needs a season. The title is fetched from TMDB if needed |
| DELETE | `/api/v1/me/progress/:kind/:tmdb_id` | Stop tracking. `204` |

### Reviews and ratings

Ratings are whole numbers from 1 to 10. Reviews are visible to every signed-in user; only the author can change or delete one. Each user can review a title once (a second attempt is `409 conflict`); deleting a review lets them review it again. Reviews expose the author's `id`, `display_name` and `avatar_url` only, never their email. Limits: title 200 characters, text 10,000; both are optional, so a bare rating is fine.

| Method | Path | Description |
|---|---|---|
| POST | `/api/v1/movies/:tmdb_id/reviews`, `/api/v1/shows/:tmdb_id/reviews` | Body `{rating, title?, content?}`. The title is fetched from TMDB if needed. `201` with the review |
| GET | `/api/v1/movies/:tmdb_id/reviews`, `/api/v1/shows/:tmdb_id/reviews?page=&per_page=` | `{reviews, summary:{count, average}, page, per_page, total}`, newest first. `average` is rounded to one decimal and is 0 with no reviews. A title nobody has reviewed (or that was never stored) returns an empty page without calling TMDB |
| GET | `/api/v1/me/reviews?page=&per_page=` | Your reviews, newest first, each with its `movie` or `show` |
| GET | `/api/v1/reviews/:id` | One review with its title |
| PATCH | `/api/v1/reviews/:id` | Author only. Any of `rating`, `title`, `content`; omitted fields are unchanged |
| DELETE | `/api/v1/reviews/:id` | Author only. `204` |

Pagination: `page` defaults to 1 and `per_page` to 20 (maximum 100, larger values are clamped); non-numeric, non-positive or absurdly large (`page` over 1,000,000) values are `400`.

## CORS

Origins listed in `CORS_ALLOWED_ORIGINS` may make credentialed requests (cookies). Others get no CORS headers.

---
*Keep this file in sync with `setupRouter` in `backend/cmd/server/main.go`; every new endpoint ships with its entry here.*
