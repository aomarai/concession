# Concession — Agents Guide

Guidance for AI assistants working on **Concession**: a collaborative movie and TV show watchlist app. Go (Gin) backend, React frontend (Phase 5, in progress), PostgreSQL (SQLite for local/tests).

Progress is tracked in GitHub issues (one per phase, see "Roadmap") with a branch per phase (`phase-N-...`).

## Layout

```
concession/
├── .devcontainer/          # Dev container (Go + Node)
├── .github/workflows/      # CI (gofmt, vet, test; frontend build) and image publishing (ghcr.io)
├── deploy/helm/concession/ # Helm chart (API + frontend; external Postgres; not yet linted/rendered in CI)
├── docker-compose.yml      # Local Postgres; `--profile app` adds the API and frontend containers
├── .env.example            # Variables for docker compose (copy to .env)
├── backend/                # Go module github.com/aomarai/concession (Dockerfile)
│   ├── cmd/server/main.go  # Entry point: config, DB, router, graceful shutdown
│   └── internal/
│       ├── auth/           # Sessions, cookies, Google user find/create
│       ├── catalog/        # Fetch-and-store titles from TMDB (movies, shows, seasons, genres) + popular/recommendation discovery
│       ├── tmdb/           # TMDB v3 API client (bearer token, TTL cache)
│       ├── config/         # Env config (go-envconfig), OAuth config
│       ├── domain/         # GORM models + cascade delete helpers
│       ├── watchlist/      # Watchlist/item CRUD, ordering, role checks (owner/editor/viewer) and JSON import/export
│       ├── progress/       # Per-user watch status, show season/episode progress and next-episode lookup
│       ├── reviews/        # Ratings (1-10) and reviews; one per user per title; author-only edits
│       ├── events/         # In-process pub/sub hub behind the live-update (SSE) stream
│       ├── friends/        # Friend requests and the friends list (one Friendship row per user pair)
│       ├── notifications/  # Per-user notifications; other services create them via a Notifier interface
│       ├── userref/        # Resolve a user by username, e-mail or ID
│       ├── paging/         # page/per_page normalization shared by list endpoints
│       ├── svcerr/         # Sentinel errors services return; mapped to HTTP in handlers
│       ├── keyedlock/      # Per-key mutexes to make check-then-write sequences atomic
│       ├── handlers/       # Gin handlers and middleware (auth, CORS, health, errors)
│       ├── logging/        # slog JSON logger + request middleware
│       ├── mail/           # Transactional mail: SMTP sender + templates (nil when MAIL_SMTP_HOST is empty)
│       └── testutil/       # Shared test helpers (in-memory DB, failure injection)
├── docs/                   # API.md (endpoint reference), DEVELOPMENT.md (setup, testing, coverage)
├── design/                 # Design tokens (tokens.json), brand files (brand/), FigCraft prototype
└── frontend/               # Vite + React + TS + Tailwind + React Query (Dockerfile, nginx.conf.template)
    └── src/                # api/ (typed fetch client + endpoints), pages/, components/, lib/, test/
```

## Conventions

- Routes live under `/api/v1`, registered in `setupRouter` in `cmd/server/main.go`. `/healthz` is outside the prefix.
- Errors: always use `handlers.RespondError(c, status, code, message)` → `{"error":{"code","message"}}`. Services return `svcerr` sentinels (or `catalog.ErrUpstream`); handlers map them with `handlers.RespondServiceError`. Non-members get 404 (not 403) so private lists are not revealed. Access = owner, or an *accepted* collaborator's role, or read-only viewer for anyone on a `public` list (`watchlist.access`); pending invites grant nothing.
- Services take small interfaces (e.g. `watchlist.Catalog`) so tests can fake TMDB; use `keyedlock` for read-then-write sequences and DB constraints for cross-process safety.
- Pass `c.Request.Context()` through to services/DB (`db.WithContext(ctx)`) so cancellation works.
- Use `logging.FromContext(ctx)` for logs; log structured key/values, never secrets.
- Models embed `domain.BaseUUID` (UUID PK, soft delete). Soft deletes do not fire FK cascades, so use the `Delete*Cascade` helpers.
- Live updates: services publish tiny change events (what changed, never contents) through a nil-safe `Publisher` after a *successful* write; the SSE handler re-checks access per event and only ends a stream on "not found", not on transient DB errors. Streams must end at shutdown (hub.Close).
- People in API responses are always `domain.PublicUser` (id, display name, avatar), never e-mail. Notifications are best-effort side effects: services call a nil-safe `Notifier` and log failures instead of failing the action.
- Transactional mail goes through `internal/mail` with the same nil-safe contract: `New` returns a nil `Sender` when `MAIL_SMTP_HOST` is empty and callers log-and-continue instead of failing the request. Templates and the token TTLs (`VerificationTTL`, `ResetTTL`) live there — anything that stores a verification or reset token uses those constants so the mail and the database agree on expiry. Never log mail contents.
- Friendships use a canonical user pair (`domain.OrderedPair`) with a unique index; declining/cancelling/unfriending hard-deletes the row.
- Collaborators are hard-deleted on removal/decline (unique list+user index), so people can be re-invited; invitations are `Collaborator` rows with status `pending`.
- Account deletion uses `domain.PurgeUser`: a hard delete (soft-deleted rows included) in one transaction, because the e-mail, sessions and OAuth links must really go and the unique indexes must be freed. Postgres enforces the foreign keys to `users`, so any new table that references a user must be added to `PurgeUser`; `TestPurgeUserOnPostgres` (set `TEST_POSTGRES_DSN`, see `docs/DEVELOPMENT.md`) catches a miss, SQLite tests cannot. It locks the user row first so in-flight writes finish before the purge looks at their tables, and uses subqueries (not ID lists) so a huge account cannot hit the bind-parameter limit. In GORM, take a fresh `tx.Unscoped()` per statement: a reused handle accumulates conditions. Writes that create a row pointing at another user (e.g. `friends.Send`) share-lock that user's row (`clause.Locking{Strength: "SHARE"}`) in their transaction, so a concurrent deletion cannot leave an orphan; use `testutil.NewPostgresDB` for tests that need real locking.
- Usernames chosen by people are `a-z0-9._-`, 3-32 characters, never containing `@` (so they cannot collide with the e-mail lookups used by invitations and friend requests); uniqueness is the unique index plus `TranslateError` (a duplicate is `gorm.ErrDuplicatedKey`), not a check-then-write.
- Reviews are hard-deleted (so the unique user+title index allows re-reviewing); watchlists, items and other models soft-delete.
- Titles: metadata comes from TMDB and both movies and shows are looked up by TMDB ID. Shows also store a nullable, unique `TVDBID` (read from TMDB `external_ids`) as their TVDB external key.
- `WatchlistItem` must reference exactly one of movie/show matching `ItemType` (enforced in `BeforeSave`).
- Login is Google OAuth or a local password (bcrypt, 12-character minimum), both resolving the same `domain.User`; `PasswordHash` is `json:"-"` and `HasPassword` is derived on load. Every local sign-in failure returns the same `401` (and an unknown identifier burns one bcrypt comparison) so responses cannot be used to enumerate accounts. A Google identity joins an existing password account only when both sides prove the address — Google's `email_verified` and the local account's `is_email_verified`; an unverified local account with the same address is never absorbed (the unique index refuses the duplicate, so that Google sign-in fails rather than taking the account over).
- Password reset and e-mail verification run on `domain.EmailToken`: the raw token exists only in the e-mailed link, the row stores its hash, and consuming one is a conditional update so two confirms cannot both win. Completing a reset revokes every session of the account. The reset request endpoint answers the same `200` message for unknown addresses, suppressed duplicates and failed sends, and `503 service_unavailable` when no mailer is configured; the per-account cooldown (one live link at a time) keeps it to at most one mail per hour. Registration e-mails a verification link (log-and-continue — registration never fails over mail); the authenticated resend retires the previous unused link and carries its own per-IP and per-account budgets; verification consumes the link and sets `is_email_verified`.
- Tests: `cd backend && go vet ./... && go test ./...`. Use `testutil.NewDB` (in-memory SQLite); never call real external APIs in tests (use `httptest` servers). Test DB failure paths with `testutil.FailOn`.
- **Coverage:** aim for 100% of statements. `backend/scripts/coverage.sh` enforces the ratchet in `backend/.coverage-threshold`; raise it when coverage improves, never lower it. Make error paths testable (inject dependencies / package vars) rather than leaving them uncovered.
- **Docs:** every change that adds or alters an endpoint, config variable, or workflow updates `docs/API.md`, `docs/DEVELOPMENT.md`, `backend/.env.example`, and this file in the same PR.
- Format with `gofmt`; CI rejects unformatted code.
- **Frontend:** work test-first (Vitest + Testing Library, `vi.mock('../api/endpoints')`; never hit a real backend in tests). `npm test` enforces **100%** statement/branch/function/line coverage (`frontend/vite.config.ts`; only `main.tsx` is excluded). All HTTP goes through `src/api/client.ts` (`/api/v1`, cookie session, `ApiError` from the error envelope). Dev server proxies `/api` to the backend (`BACKEND_URL`, default `http://localhost:8080`).
- **Design system:** build UI from the shared components (`Button`, `TicketCard`, `ListCard`, `PopRow`, `SegmentedControl`, `RatingInput`/`RatingDisplay`, `StatusChip`, `Poster`, `Avatar`, `Alert`, `Pager`) and the `cn-*` / `t-*` classes in `src/index.css`; colours only through tokens (`design/tokens.json` → `npm run tokens` → `src/styles/tokens.css`, never hand-edited). Follow Apple's HIG: 44pt hit targets, real radio groups for choices, 16px inputs. Motion is the spring in `src/lib/spring.ts` (`usePop`), transform only, off under reduced motion; no CSS ease-in-out bounces. Brand files live in `design/brand/`.

- **Rate limits:** `internal/ratelimit` (in-memory token bucket, a concurrency gate and a failure-count `Lockout`; a nil limiter allows everything, which is how a limit is switched off). Apply with `handlers.RateLimit(limiter, handlers.ClientIPKey|UserKey)`; routes that need their own budget get it through a `Limit*` setter on their handler, wired in `setupRouter` from config. Denials are `429` `rate_limited` with `Retry-After`. The client IP honours `X-Forwarded-For` only from `TRUSTED_PROXIES`. The sign-in lockout (`RATE_LIMIT_LOGIN_PER_ACCOUNT_PER_HOUR`, default off) counts failed `POST /auth/login` attempts per **raw identifier** — never the resolved account — so a lockout cannot be probed to enumerate accounts; `HandleLogin` checks it before authenticating and resets it on success.
- **Containers:** the backend image needs cgo (sqlite driver), so it is built and run on Debian. The frontend image is nginx serving the SPA and proxying `/api` (unbuffered, long read timeout for SSE). The `docker` CI job builds and smoke-tests the stack; keep `docker compose --profile app` working.

## Configuration

See `backend/.env.example`. Secrets (Google client secret, TMDB token, SMTP password) live in `backend/.env` (gitignored) or the environment, never in the repo.

## Roadmap

0. Foundations / CI / dev env
1. TMDB integration and catalog
2. Watchlists and watch progress
3. Reviews and ratings
4. Sharing, collaboration, notifications, live updates
5. Frontend
6. Polish and deployment
