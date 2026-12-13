# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

Cadence Cards: an SM-2 spaced-repetition flashcard app with Claude-powered study assistance. It is
a from-scratch Go + HTMX rewrite of the sibling `cadence-cards-svelte` project
(SvelteKit/Prisma/PostgreSQL), with **zero NPM dependencies**, **SQLite**, and a **single
container**. The Svelte repo is the reference for feature parity — never modify it from here.

## Commands

```bash
go test ./...        # all tests (pure logic + store + httptest handler tests)
go vet ./...
gofmt -l .           # must print nothing

# Run locally (no container needed; AI_API_KEY optional — AI features
# degrade to error bubbles without it).  These inline vars are optional if
# they are set in ./.env, which the binary reads at startup; anything already
# in the environment takes precedence over the file.
DB_PATH=./dev.db COOKIE_SECURE=false ENABLE_PUBLIC_REGISTRATION=true \
  go run ./cmd/cadence            # → http://localhost:3000

# Create a user when public registration is off (prompts for name/password)
go run ./cmd/cadence -create-user you@example.com

# Reset a forgotten password (prompts; signs that user out everywhere)
go run ./cmd/cadence -reset-password you@example.com

# List the accounts in the database
go run ./cmd/cadence -list-users

# Container (final image is fedora:44; unit tests run inside the build).
# Deployed via the Quadlet unit in deploy/ — see the README's Deployment section.
podman build -t localhost/cadence-cards .
```

There is no frontend build step: `web/templates` and `web/static` are embedded
via `go:embed` and served from the binary (as is the root `VERSION` file).
Editing them requires a rebuild.

### Leave nothing running

**The user starts the app.** Don't run `go run ./cmd/cadence`, `podman run`, or
`systemctl --user start cadence-cards` to hand over a live instance — say what to start and let them
start it. If you need a server for your own
verification, run it on a non-default port against a throwaway `DB_PATH` (never `./dev.db`), and
**kill it before you finish the task**, not at the start of the next one. The same goes for any
other background process, watcher, or container you start: clean up in the turn that created it, and
say so. Ending a turn with something still listening is a bug.

## Architecture

Request flow: **middleware chain → handler → store → SQLite**, with templates rendered server-side
and HTMX swapping fragments.

- `version.go` (repo root, `package cadence`) — embeds the root `VERSION` file as
  `cadence.Version`, the **single source of truth** for the release number: the startup log, the
  sidebar badge, and `-version` all read it, and nothing at runtime can override it. Keep it
  stdlib-only — `internal/` packages import it, so any `cadence-cards/...` import here would cycle.
  A root package is required because `go:embed` cannot reach outside its own directory, and
  `git describe` is unavailable at build time (`.git` is `.containerignore`d). See `docs/VERSIONING.md`.
- `cmd/cadence/` — wiring only: config → store/migrations → server → graceful shutdown; hourly
  maintenance ticker (session cleanup, idle-chat eviction and rate-limiter pruning via
  `srv.Cleanup`, and the nightly question
  pre-generation batch via `internal/pregen`); `-version`, `-create-user`, `-reset-password`, `-list-users`, and `-backup` CLI. `-version` is handled before
  the logger, `config.Load`, and `store.Open`, so it works with a broken env and never migrates.
  `docs/USER_MANAGEMENT.md` documents the account commands and the auth path they feed.
- `internal/config/` — env parsing (`PORT`, `DB_PATH`, `AI_*`, `CLAUDE_EFFORT`/`_QUESTION_EFFORT`,
  `ENABLE_PUBLIC_REGISTRATION`, `COOKIE_SECURE`, `DISABLE_RATE_LIMITING`). `AI_PROVIDER` selects
  the backend and presets `AI_BASE_URL`/`AI_MODEL`/`AI_ASSISTANT_NAME`; the `CLAUDE_*` names that
  `AI_API_KEY`/`_MODEL`/`_QUESTION_MODEL`/`_MAX_TOKENS` replaced are still read as **fallback
  aliases** (via `env(...)`), so existing env files keep working — don't drop them.  `Load` first reads `./.env` (`dotenv.go`) and exports
  only keys **not already in the environment**, so the real environment always wins and a stray
  `.env` can never override the container's env. A missing file is fine; `.env` is
  `.containerignore`d, so this is local-dev only.
- `internal/sm2/` — pure SM-2 algorithm, a port of the Svelte app's `sm2.ts` **including its
  tests**, verbatim except for three deliberate deviations the JS source lacks: `DaysBetween` rounds
  instead of floors (DST fix); easiness is put through `RoundEasiness` (2 dp) so the
  binary-inexact EF increments cannot accumulate into stored values like `2.8000000000000003`
  (rounding is finer than the smallest increment the formula produces, 0.02, so no due date moves);
  and `CORRECT_WITH_HESITATION` grows the interval half as much as SM-2 would
  (`HesitationSecondInterval` = 3 days at rep 2, then `interval × (1 + (EF−1)/2)`, floored at
  `interval + 1`), because classic SM-2 separates q=4 from q=5 only by 0.1 EF, which scheduled a
  hesitant answer within a day of a perfect one. Easiness still follows the standard formula, and
  the YAML format is unaffected (it stores state, not the rule). `now` is always injected as a parameter.  Due-ness uses **local-midnight day
  boundaries** (`time.Local`), so the container's `TZ` matters.
- `internal/yamlio/` — deck export/import, **byte-compatible** with the Svelte app's npm-yaml format
  (key order, defaults, `# ...` metadata header, date-only `LastSeen` as UTC calendar date,
  `Reverse*` twins, Easiness ≥ 1.3 with **no upper cap**). Golden tests pin the format — if they
  fail, fix the code, not the golden file, unless the format change is deliberate on both apps.
  `topic.go` adds a **topic** format (a mapping: optional `Provenance:` + `Topic:` config +
  optional `Decks:` with their settings and cards) that is **Go-only** — the Svelte app has no
  counterpart, so it is free to
  evolve. Its per-deck card blocks are built by the shared `cardNodes`/`decodeCard`, so they stay
  identical to the deck format; `TestTopicCardBlockMatchesDeckFormat` is the guard. `Provenance`
  (`Author`/`License`/`Source`, all optional free text) is a **sibling** of `Topic:`, not three more
  keys inside it: everything under `Topic:` is prompt configuration that `internal/claude` feeds to
  the tutor, and keeping the blocks apart is what stops a licence string from ever reaching a
  prompt. It is emitted **first**, ahead of `Topic:`, because a real topic's `Example`/`Question`
  run to thousands of characters on one escaped line and bury anything below them
  (`TestExportTopicProvenanceGolden` pins the position). Key order means nothing to the parser —
  `Detect` and `ImportTopic` both find their blocks by name. It persists to
  `topics.author/license/source`, so attribution survives an import instead
  of being laundered by the next export; a malformed `Provenance:` costs the attribution, never the
  cards. The block is omitted from an export entirely when nothing is set. A deck file is a
  sequence and a topic file is a mapping, which is what `Detect` keys on to route `POST /import`.
  The import page's live "what did I paste?" hint goes through `POST /import/detect`, which runs the
  *same* `Detect` and parsers — never re-sniff the format in `app.js`, or the hint will drift from
  what the import actually does.
- `internal/store/` — **all SQL lives here**, one file per aggregate.  Migrations are embedded
  `.sql` files in `store/migrations/`, applied in filename order and tracked in `schema_migrations`
  (forward-only; add `0002_*.sql` etc., never edit an applied migration).  YAML import goes through
  `sm2.RoundEasiness` in `setScheduleState`, so a Svelte export's raw float64 easiness cannot
  reintroduce the drift `0005_round_easiness.sql` cleaned out of existing rows.
  `docs/DATA_MODEL.md` is the column-level reference for every table and for how SQLite is used.
- `internal/ratelimit/` — in-memory port of the Svelte rate limiter (general
  1000 req/15 min per IP; auth 3 fails/30 min; IP cooldown/lockout; account lockout). Constants
  mirror `rate-limiter.ts` — keep them in sync conceptually.
- `internal/claude/` — provider-neutral `Client` (`client.go`) over one `backend` (`backend.go`)
  chosen by `AI_PROVIDER`: `anthropic.go` (the `anthropic-sdk-go` code: cache breakpoints, adaptive
  thinking, effort, native Message Batches) or `openai.go` (stdlib-only OpenAI chat-completions
  client for Mistral/OpenAI/Ollama/…: parts joined per turn, cache flags and effort dropped, string
  *or* chunk-array content, leading `<think>` stripped, own 429/5xx retries). Operations only ever
  build `turn`s and call `generateText` — never add provider-specific code to them. The package
  keeps the name `claude` because the prompts are Claude's. Prompt builders ported verbatim from
  `prompts/study-assistance.ts` (`prompts.go`), and the three operations (`study.go`):
  GenerateQuestion (extracts `<question>` tag), ChatAboutQuestion, ChatAboutTopic. `suggest.go` adds
  a fourth, **Go-only** operation (no Svelte counterpart): SuggestTopicConfig proposes a topic's
  seven prompt fields from a one-line description, so `POST /topics/suggest` can fill the topic
  form's *blank* inputs (never overwriting typed ones) by re-rendering the `topic_form_fields`
  partial. Its instructions **quote the identity sentence `GeneratePrompts` builds** — that is what
  keeps a suggestion grammatical in the slot it lands in, so changing the template means changing
  the quote (`TestSuggestInstructionsQuoteTheRealTemplate` guards it). Blank fields fall back to
  `claude.PromptDefaults`, which the form shows as input placeholders. Card content is
  always fetched **server-side by scheduleId** — the browser never supplies prompt text. Prompts
  carry `cache_control` breakpoints at stable-prefix boundaries (max 4 per request — count them
  when adding one); question generation routes to `AI_QUESTION_MODEL` (and `CLAUDE_QUESTION_EFFORT`)
  when set; every backend maps API failures (`statusSentinel`) to the same typed sentinels (`ErrRateLimited`/`ErrOverloaded`/`ErrBadAuth`/`ErrRefused`)
  that `internal/server/ai_errors.go` turns into distinct error-bubble copy at HTTP 200, naming the
  assistant as `AI_ASSISTANT_NAME` does (templates read it via the `assistant`/`Assistant` funcs that
  `buildTemplates` adds — use those, never a literal "Claude", in user-visible copy). A client
  built without `AI_API_KEY` (except `openai-compatible`, where a local server needs none) short-circuits **before** the request with `ErrNotConfigured`:
  otherwise the SDK spends a round-trip on its own credential discovery and fails with a local
  error carrying no HTTP status, which `classifyAPIError` cannot recognise — so every AI feature
  would report a generic "try again" for a condition retrying can never fix.
- `internal/samples/` — the bundled sample topics behind `GET /samples`, one topic-format YAML file
  each in `web/samples/` (embedded as `web.Samples`, deliberately **outside** `web.Static` so they
  never feed `assetVersion`). There is **no manifest**: the catalog is built by parsing the files
  with the same `yamlio.ImportTopic` the import route runs, so title/blurb/counts cannot drift from
  what adding one produces, and dropping a file in the directory is the whole of adding a gallery
  entry (filename order = display order, slug = basename). Adding a sample goes through the shared
  `topicImportParams` + `store.ImportTopic` — there is no second, quieter importer — so a repeat add
  auto-suffixes the name rather than failing. `samples_test.go` is the gate: every file must parse
  clean, fill all seven prompt fields, carry `Provenance`, and contain **no SM-2 state**, so cards
  arrive new and the first study session is a full one. A broken sample fails `go test` (and the
  container build), never a new account's first click.
- `internal/chat/` — the **ephemeral** chat-transcript store: a mutex-guarded in-memory map keyed
  by a random 128-bit ID, scoped to (user, topic, schedule — 0 for topic chat). Nothing is written
  to SQLite; transcripts vanish on restart or after `chat.IdleTTL` (24h idle, evicted by
  `Server.Cleanup` on the hourly ticker). `Get` treats missing and not-owned identically and
  returns a copy, so the AI call runs without the lock. Handlers authorize the topic/schedule via
  the store *before* creating a conversation, since this package does no authorization of its own.
- `internal/pregen/` — nightly job pre-generating questions for cards due within
  24h (`generated_questions` table, consumed on serve, invalidated on card edit/reset). The
  *how* is per provider, inside `claude.Client.GenerateQuestionBatch`: a backend implementing the
  optional `batcher` interface batches natively (Anthropic's Message Batches, half price); any
  other runs the sequential fallback in `batch.go` — one live request per card, `AI_PREGEN_INTERVAL`
  apart, ending early (but keeping its results) on a rate limit or rejected key.
  Deliberately **not** on the `server.AI` interface — handlers never batch, so handler tests stay
  offline; the runner is wired only in `cmd/cadence` with the concrete `*claude.Client`.
  Config: `DISABLE_QUESTION_PREGEN`, `QUESTION_PREGEN_HOUR` (local time), `AI_PREGEN_INTERVAL`.
- `internal/markdown/` — goldmark wrapper (GFM) for Claude's replies **and** for card
  `Front`/`Back`/`Note`, which are authored as markdown and rendered wherever a card is read.
  Raw HTML is dropped, not escaped-and-shown (no `html.WithUnsafe`), and the same setting keeps
  goldmark's `IsDangerousURL` filtering `javascript:`/`vbscript:`/`file:`/non-image `data:`
  destinations; this is the XSS boundary — do not change it. `PlainText` is the second entry
  point: it walks the parsed AST (never a regex, so a literal `*` in prose is never mistaken for
  emphasis) to reduce markdown to one line of visible text, for the card table cells and the
  dashboard's activity list where rendered HTML would break the layout. `Wrap` is the third: it
  reflows only `Paragraph` nodes' source (list markers and `>` prefixes kept, continuation lines
  hanging-indented, code spans and hard breaks intact, block-starting words like `-`/`1.`/`#` never
  put at a line start) and **refuses** any result whose rendered HTML differs from the input's, so it
  can only ever move soft line breaks. It backs the card form's "Wrap at 80 columns" button
  (`POST /cards/wrap-note`, note only, nothing saved until submit). Two consequences worth
  knowing: card **search** (`store.ListCards`) still does `LIKE` against the raw source, so a
  phrase straddling markup won't match; and `img-src 'self' data:` means a remote image in a card
  never loads, leaving its alt text.
- `internal/server/` — handlers stay thin: parse form → store/AI call → render page or fragment.
  `render.go` parses one independent template set per page (layout + all partials + page) and
  a partials-only set for fragments.  `server.go` registers every route (Go 1.22+ method patterns on
  stdlib mux).
- `web/` — `templates/layout/` (base = app shell with sidebar, auth = centered card),
  `templates/pages/` (each defines `title` + `content`), `templates/partials/` (named `{{define}}`s
  used as HTMX fragments), `static/` (vendored `htmx.js` 2.0.10, unminified, `app.js`, `app.css`,
  favicon), `samples/` (the bundled sample topics — see `internal/samples/`).
  With no package manager, `web/VENDOR.md` **is** the lockfile for the vendored files —
  version, source URL, SHA-256 — and `web/vendor_test.go` fails the build (including the container
  build) when the record and the embedded bytes disagree, so a drop-in and its record change in the
  same commit.  No Go test executes htmx; VENDOR.md lists the client-side flows to walk by hand
  after an upgrade.

### Domain model

`users → topics → decks → cards → schedules`, all cascade-deleting downward.  A card has one
schedule per study direction (`is_reversed`, `UNIQUE(card_id, is_reversed)`); SM-2 state lives on
the schedule. Chat transcripts are **not** in the database (see `internal/chat/`; migration 0007
dropped the old `conversations`/`chat_messages` tables). Topics carry six prompt-config columns consumed by `internal/claude` (plus `name`,
the seventh `TopicConfig` field), and three provenance columns (`author`, `license`, `source`) that
no prompt ever sees. Tags are
a JSON array in `cards.tags` (queried with `json_each`). Timestamps are RFC3339 UTC `TEXT` with
millisecond precision (`store.timeFormat`).

## Load-bearing invariants

- **Optimistic locking**: `cards.version` and `schedules.version` are compare-and-incremented (`...
  WHERE id = ? AND version = ?`); a miss returns `store.ErrVersionConflict`, which handlers map to
  **HTTP 409**. The study UI depends on the 409 flow (`grade_conflict` fragment auto-refetches the
  card).  htmx swaps error bodies only for 409 and 422 (validation) because `base.html` whitelists
  them via `responseHandling` in the `htmx-config` meta tag — other 4xx/5xx are discarded, so an
  error fragment must ship with one of those two statuses.
- **Authorization in the transaction**: every mutating store method takes `userID` and scopes rows
  via joins up to `topics.user_id` *inside the same transaction as the write* (ports the Svelte
  app's ATOMICITY.md discipline).  Handlers never check ownership themselves. Missing-or-not-owned
  is one error: `store.ErrNotFound`.
- **Strict CSP, deliberately tighter than the Svelte app**: no `unsafe-inline`, no `unsafe-eval`, no
  nonces. Consequences: no inline `<script>`/`style=` attributes in templates (the progress bar uses
  `data-progress` + `app.js` for this reason), no `hx-on:*` attributes, and htmx runs with
  `allowEval:false`. All client behavior is declarative htmx attributes or delegated `data-*`
  listeners in `app.js` (re-initialized on `htmx:afterSwap`).
- **Study session state lives in the query string** (`deckIds` repeated, `priority`, `includeNew`,
  `limit`, `total`, `completed`, plus the current card's `scheduleId`, pushed by `handleStudyNext`
  via the `HX-Push-Url` header) — the server is stateless and a refresh re-serves the same card.
  Always read repeated params with `url.Values["deckIds"]` (one parser covers query and form);
  reading only the first value was a bug in the Svelte app that this rewrite deliberately fixes
  (along with honoring `priority`/`includeNew`/`limit`). Chat transcripts are the exception: they
  are **ephemeral, in server memory only** (`internal/chat`) — never persist them — and the DOM
  carries only the opaque conversation ID; never replay browser-supplied history to Claude. A
  refresh re-serves the card but not its chat (the pending stub asks for a fresh question), and a
  send on a vanished or foreign ID gets the "expired" error bubble at 200, not a 404 (htmx would
  discard the body).
- **Client IP**: trust only the rightmost `X-Forwarded-For` entry (the one `tailscale serve`, or
  any front proxy, wrote); everything to its left and `X-Real-IP` are spoofable — `tailscale serve`
  passes a client's `X-Real-IP` straight through. `TestResolveClientIP` pins this. CSRF
  protection is SameSite=Lax cookies + the `Sec-Fetch-Site`/Origin check middleware on non-GET
  requests.
- **SQLite specifics**: single connection (`SetMaxOpenConns(1)`), WAL, `busy_timeout=5000`, foreign
  keys ON — set in `store.Open`. Unique-constraint violations are detected by error-string match in
  `isUniqueViolation` and surfaced as `store.ErrDuplicate`.

## Conventions

- Adding a page: create `web/templates/pages/<name>.html` defining `title` and `content` (it is
  auto-discovered; login/register are the only pages using the auth layout), add the handler in the
  matching `handlers_*.go`, register the route in `server.go`. Fragments go in `templates/partials/`
  and are rendered with `s.fragment(w, status, "name", data)`.
- Template helpers live in the `funcMap` in `render.go` (`dict`, `deref`, `formatDatePtr`,
  `markdown`, ...). Prefer a typed data struct built in the handler over `dict` for any partial
  rendered from Go code (they execute against zero values in `render_test.go`), and a funcMap
  helper over pushing logic into templates.
- Structured logging via `log/slog` (JSON in production); never `fmt.Println` in server code. Auth
  events log with IP/email; the request logger adds request IDs and durations.
- Store methods return the typed errors (`ErrNotFound`, `ErrVersionConflict`, `ErrDuplicate`);
  handlers translate via `s.storeError` or bespoke form re-renders. Compare with `errors.Is`.
- Tests: pure packages test against injected `now`; store tests use a temp-file DB per test; handler
  tests (`internal/server/server_test.go`) run the full middleware stack via `httptest` with
  `stubAI` — extend `testApp` rather than hand-rolling requests. AI calls must stay behind the
  `server.AI` interface so they remain stubbable.
- YAML/SM-2 behavior changes must round-trip against the Svelte app: its exports must import here
  and vice versa (see `TestImportSvelteExportFixture` and `TestExportGolden`).

## Deployment notes

Rootless Podman on Fedora, run by systemd from the Quadlet unit `deploy/cadence-cards.container`
(container `cadence-cards`, image `localhost/cadence-cards`). It publishes `127.0.0.1:3000` only and
`tailscale serve` provides HTTPS in front of it — there is no nginx and no compose file. Config comes
from `cadence-cards.env` beside the unit (Podman env-file: no quote stripping). The health check is
declared in the unit, not the `Containerfile`, because Podman's OCI image format drops
`HEALTHCHECK`. The SQLite file lives in the `cadence-data` volume (`/data/cadence.db`); back it up
with `podman exec cadence-cards cadence -backup -` (never `-t`), which snapshots via `VACUUM INTO`
(WAL-safe against the live server, and deliberately non-migrating — a `podman run` of a freshly
built image can carry a newer binary than the running one). `TZ` should be set to the users' timezone for correct
SM-2 due dates. There is no `AUTH_SECRET` — sessions are random server-side tokens (SHA-256-hashed
at rest in the `sessions` table).
