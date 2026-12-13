# Cadence Cards

A self-hosted flashcard app with SM-2 spaced repetition, where **an AI tutor quizzes you** instead
of just showing you the answer. Each card becomes a question generated from its content; you type
your answer, the tutor tells you what you got right and where you were fuzzy, and then you grade
yourself. The tutor is Claude by default; Mistral, OpenAI, or any OpenAI-compatible server (such as
a local Ollama) work too — see [AI providers](#ai-providers).
The whole thing is a single Go binary and one SQLite file — one container to run, one file to back
up, no NPM, no build step.

<img src="docs/images/01-study-session.png" width="700"
     alt="A study session: the card panel on the left with grade buttons, and Claude's chat on the
          right explaining a Spanish subjunctive answer">

New to this codebase? [`docs/ARCHITECTURE.md`](docs/ARCHITECTURE.md) walks through how the app is
put together, request flow, and one feature traced end to end;
[`docs/DATA_MODEL.md`](docs/DATA_MODEL.md) is the table-by-table schema reference and how SQLite is
used; [`docs/USER_MANAGEMENT.md`](docs/USER_MANAGEMENT.md) covers accounts, the user-management CLI
and how authentication works.

## Features

### Organize your material

- **Topics → decks → cards.** Topics group decks; decks group cards. Deleting cascades downward.
- **Custom field labels per deck** — "Front"/"Back" by default, but a language deck might use
  "English"/"Spanish".
- **Bidirectional decks** study both front→back and back→front, with *independent* SM-2 state for
  each direction. Knowing "hola → hello" doesn't mean you know "hello → hola", and the app tracks
  them separately.
- **Priority A / B / C** per card, so high-priority material comes up first in a session.
- **Tags** (free-form, chip-style entry) and a **note** field per card for context that isn't part
  of the question or answer.

### Study with an AI tutor

- The tutor reads the card server-side and asks you a question about it — not the literal card front,
  but a question that tests whether you actually understand it.
- Answer in the chat and get a reply that corrects and expands. Enter sends, Shift+Enter adds a
  newline. Replies render as Markdown and each has a copy button.
- **Show/Hide answer** whenever you want to check yourself.
- Grade with three buttons: **Perfect Recall** (I knew it immediately), **Correct with Hesitation**
  (I had to think), **Incorrect** (I didn't remember). The app tells you when the card comes back.
- **Changed your mind? Regrade.** Clicking a different grade rewinds the schedule to its
  pre-review state and reapplies, so second-guessing yourself never compounds the interval.
- **Skip** a card without grading it, with a confirmation so you don't do it by accident.
- A progress bar tracks the session, and **the whole session lives in the URL** — including the
  current card. Refresh, hit back, or bookmark mid-session and you come back to the same card.
  Chats are **ephemeral**: they are held in server memory only, never written to the database,
  so a refresh starts that card's chat over with a fresh question.

### Set up a session the way you want

Before starting, you see how many cards are due in each priority band, then choose:

- **Which decks** — any subset, with All / None shortcuts and card counts.
- **Priority** — all, or only A, B, or C.
- **New cards** — include or exclude cards you've never studied.
- **Card limit** — no limit, or 10 / 20 / 30 / 50 / 100 (default 20).

Within the session, cards are drawn from the highest-priority band that still has due cards, chosen
at random within that band.

### Spaced repetition (SM-2)

The classic SuperMemo-2 algorithm: grades map to quality 5 / 4 / 0; easiness updates by
`EF + (0.1 − (5−q)(0.08 + (5−q)·0.02))` with a floor of 1.3 and no ceiling; intervals go 1 day →
6 days → `round(interval × easiness)`; an incorrect answer resets the interval to 1 day and the
repetition count to 0.

One deliberate departure: in classic SM-2, *Correct with Hesitation* only differs from *Perfect
Recall* by 0.1 easiness, which lands it within a day or so of the same due date. Here a hesitant
answer grows the interval half as much: 3 days instead of 6 at the second repetition, then
`round(interval × (1 + (easiness − 1)/2))`, always at least a day longer than before. A 6-day card
with easiness 2.7 goes to 11 days instead of 17.

Due dates use **local-midnight day boundaries**, so a card due "tomorrow" is available at midnight
in your timezone — which is why `TZ` matters (see [Configuration](#configuration)).

Every card's page shows its SM-2 parameters (repetitions, easiness, interval, last grade) for each
direction, each with its own **Reset Progress** button.

### Chat about a topic

Separate from studying, each topic has a free-form chat page — useful for "explain this differently"
or "how does X relate to Y" without being tied to a specific card.

### Tune the tutor per topic

Each topic carries its own prompt configuration, all optional and all with sensible fallbacks:

| Field | What it changes | Fallback |
| --- | --- | --- |
| Topic Description | "specializing in …" | the topic name |
| Expertise | the role the tutor takes ("a knowledgeable {topic} {expertise}") | `tutor` |
| Focus | what the tutor emphasizes when questioning you | `concepts and principles` |
| Context Type | the kind of extra context the tutor volunteers | `additional context` |
| Example | a worked exchange injected into the prompt to set the house style | a generic built-in |
| Question Prompt | extra instructions appended to every question-generation request | *(none)* |

A topic for medical terminology and one for Spanish vocabulary should be quizzed very differently;
this is where you say how.

### Find cards fast

The card list (and each deck's card table) is fully server-rendered and URL-addressable, so any
view you're looking at is a link you can share or bookmark:

- **Search** across front, back, and note (debounced as you type).
- **Filter** by topic, deck, tag, or priority — with a Reset button.
- **Sort** by front, deck, priority, or last-seen date.
- **25 per page**, with full pagination.

<img src="docs/images/02-cards-table-with-filter.png" width="700"
     alt="The Cards page with a search term entered, showing the filter row for topic, deck, tag and
          priority above the matching results">

### Import and export

- **Export** any deck as YAML, with or without SM-2 study progress. Copy it from a dialog or
  download it as `<deck_name>_cards.yaml`.
- **Export a whole topic** — its tutor configuration and, optionally, every deck and card it owns —
  as `<topic_name>_topic.yaml`. Leave the decks toggle off for a configuration-only file.
- **Import** by choosing a `.yaml` file, dropping one onto the page, or pasting YAML (1 MB limit) on
  the single **Import** page. A chosen or dropped file is read into the text box, so you can see and
  edit it before importing. The format is detected
  automatically: a list of cards goes into the deck you pick, a topic export creates a new topic with
  its own decks. The metadata header is optional either way.
- **The page tells you what you pasted** before you submit — "Topic export detected: Spanish, 2 decks,
  41 cards" — and hides the target-deck field for a topic file, which brings its own decks. The
  detection runs server-side through the same parsers the import itself uses, so the preview cannot
  disagree with the result.
- **Validation reports each bad card individually** ("Card at index 4: …") and imports the rest
  rather than aborting the whole file.
- If the YAML carries reverse-direction SM-2 parameters and the target deck is one-directional, the
  deck is switched to bidirectional so that progress is actually used.
- Importing a topic whose name is already taken **renames** it (`Spanish (2)`) rather than failing, so
  the same file can be imported repeatedly.

<img src="docs/images/03-export-deck.png" width="700"
     alt="The export dialog on a deck page, with an Include SM-2 study progress checkbox, a preview
          of the generated YAML, and Copy and Download buttons">

A **deck** export is a plain YAML list, optionally preceded by a `#` comment header:

```yaml
# ============================================
# Flashcard Deck Export
# ============================================
# Format Version: 1.0
# Deck: Vocabulary
# Creator: Sean
# Exported: 2026-08-01
# Cards: 1
# ============================================

- ID: 1
  Front: hola
  Back: hello
  Note: null
  Priority: A
  Tags:
    - greeting
  LastSeen: 2026-07-20
  Grade: CORRECT_PERFECT_RECALL
  RepCount: 2
  Easiness: 2.6
  Interval: 6
  ReverseLastSeen: null
  ReverseGrade: null
  ReverseRepCount: 0
  ReverseEasiness: 2.5
  ReverseInterval: 1
```

`Front` and `Back` are required; everything else has a default (`Priority: B`, `RepCount: 0`,
`Easiness: 2.5`, `Interval: 1`, `Tags: []`). Dates are date-only. The `LastSeen`/`Grade`/`RepCount`/
`Easiness`/`Interval` block and its `Reverse*` twin are omitted entirely when you export without
study progress. Grades are `CORRECT_PERFECT_RECALL`, `CORRECT_WITH_HESITATION`, or `INCORRECT`.

A **topic** export is a mapping instead of a list — which is how the two are told apart on import.
Only `Topic.Name` is required; `Decks` is absent in a configuration-only file, and each deck's
`Cards` entries use exactly the card format above:

```yaml
# ============================================
# Flashcard Topic Export
# ============================================
# Format Version: 1.0
# Topic: Spanish
# Creator: Sean
# Exported: 2026-08-15
# Decks: 1
# Cards: 1
# ============================================

Topic:
  Name: Spanish
  TopicDescription: Travel Spanish
  Expertise: patient tutor
  Focus: null
  ContextType: null
  Example: null
  Question: null
Decks:
  - Name: Verbs
    Field1Label: Spanish
    Field2Label: null
    IsBidirectional: true
    Cards:
      - ID: 1
        Front: hablar
        Back: to speak
        Note: null
        Priority: A
        Tags: []
```

Unlike the deck format, a topic export carries each deck's own settings (`Field1Label`,
`Field2Label`, `IsBidirectional`), so a bidirectional deck stays bidirectional even when you export
without study progress. The topic format is specific to this app and has no counterpart in the
sibling Svelte project; the card blocks inside it remain the shared, interchangeable format.

### Dashboard

Totals for topics, decks, and cards; your overall correct rate; cards due today split by priority;
and your five most recent reviews.

### Accounts and security

- Email + password accounts, bcrypt-hashed (cost 12). Public registration is **off by default** —
  a single-user or invite-only instance is the expected shape.
- Sessions are **server-side and revocable** (30 days), stored only as a SHA-256 hash. Changing your
  password signs out every other session.
- Progressive lockouts on failed logins (per IP and per account) and a general per-IP request limit.
- Strict Content-Security-Policy: no inline scripts or styles, no `unsafe-eval`. The tutor's replies
  are rendered as Markdown with any raw HTML dropped.

## Try it locally

You need **Go** (the toolchain version is pinned in `go.mod`) and nothing else. No C compiler — the
SQLite driver is pure Go. No Node, no NPM, no frontend build.

```bash
git clone <this repo> && cd cadence-cards-htmx
DB_PATH=./dev.db COOKIE_SECURE=false ENABLE_PUBLIC_REGISTRATION=true \
  go run ./cmd/cadence
# → http://localhost:3000
```

Then open http://localhost:3000/register and create an account.

Two things worth knowing on a first run:

- **`COOKIE_SECURE=false` is not optional over plain HTTP.** The app marks its session cookie
  `Secure` by default, and browsers silently drop `Secure` cookies on `http://`. Without this you
  will log in successfully and immediately land back on the login page.
- **`AI_API_KEY` is optional.** Everything works without it except the AI features (question
  generation, chat, topic suggestion, card drafting), which show error bubbles. The startup log line
  includes `aiProvider` and `aiConfigured`, so you can tell at a glance whether your key actually
  reached the process. (`CLAUDE_API_KEY`, the older name, still works.)

The database is created on first run, including its schema — there is no separate migration step.

If you prefer not to enable public registration, create the account from the CLI instead (it
prompts for a name and password):

```bash
go run ./cmd/cadence -create-user you@example.com
```

Forgotten password? The profile page needs the current one, so reset it from the CLI instead (this
also signs the user out everywhere):

```bash
go run ./cmd/cadence -reset-password you@example.com
```

To see which accounts exist (id, email, name, creation date — never password hashes):

```bash
go run ./cmd/cadence -list-users
```

[`docs/USER_MANAGEMENT.md`](docs/USER_MANAGEMENT.md) has the full detail on these commands
(scripting them with piped input, what they validate, what they invalidate) and on how
authentication itself works.

### Try the container locally

To check a freshly built image before deploying it, run a throwaway container beside (not instead
of) the deployed one:

```bash
podman build -t localhost/cadence-cards .
podman run --rm --name cadence-test -p 127.0.0.1:3001:3000 -v cadence-test-data:/data \
  -e COOKIE_SECURE=false -e ENABLE_PUBLIC_REGISTRATION=true localhost/cadence-cards
# → http://localhost:3001
```

Port 3001 and the `cadence-test-data` volume keep it clear of the deployed instance's
`127.0.0.1:3000` and its `cadence-data` volume. Add `-e TZ=...` for local due dates.

A plain `podman run` sees only the variables on its own command line: it does not read the Quadlet
unit's `cadence-cards.env`, and `.env` is never in the image. For the AI features (and the rest of
your deployed config), reuse the deployed env file and override the two settings a local http test
needs — `-e` is applied after `--env-file`, so it wins:

```bash
podman run --rm --name cadence-test -p 127.0.0.1:3001:3000 -v cadence-test-data:/data \
  --env-file ~/.config/containers/systemd/cadence-cards.env \
  -e COOKIE_SECURE=false -e ENABLE_PUBLIC_REGISTRATION=true localhost/cadence-cards
```

To pass only the key, use a bare `-e AI_API_KEY` (no value) with the variable set in your shell:
Podman copies it from there, which keeps the key out of your shell history. Don't use
`--env-file .env`: it is written for `go run` (its `DB_PATH`, `PORT` and the like are wrong inside
the container), and Podman's env-file reader keeps quotes as part of the value.

Ctrl+C stops it; `--rm` removes the container, while the volume
keeps its accounts and cards for the next run. Delete it when you are done:

```bash
podman volume rm cadence-test-data
```

**Never mount `cadence-data` into a test container.** A newer image migrates the database on
startup, under the running server and out of reach of the image it is running. To try a build
against real content, export topics or decks from the live app and import them into the test
instance instead.

## Configuration

All configuration is environment variables, and none of them are strictly required. `.env.example`
is the template for both places they come from:

- **Locally**, copy it to `.env`; the binary reads it via `config.Load` at startup. Precedence is one
  rule: **a variable already present in the environment is never overwritten by `.env`**, so an
  inline `VAR=x go run ./cmd/cadence` always wins. A missing `.env` is not an error; a malformed line
  fails startup with the file and line number.
- **In the container**, copy it to `cadence-cards.env` beside the Quadlet unit (see
  [Deployment](#deployment)), which hands every line to the container as real environment variables.
  `.env` is listed in `.containerignore`, so the image never contains one.

| Variable | Default | Read by | Notes |
| --- | --- | --- | --- |
| `PORT` | `3000` | app | The image sets `3000`, which the Quadlet unit publishes; effectively local-dev only. |
| `DB_PATH` | `/data/cadence.db` | app | The image sets the volume path. Set `./dev.db` locally. |
| `AI_PROVIDER` | `anthropic` | app | `anthropic`, `mistral`, `openai`, or `openai-compatible` (any other server speaking the OpenAI chat-completions API — see [AI providers](#ai-providers)). |
| `AI_API_KEY` | *(empty)* | app | Alias: `CLAUDE_API_KEY`. The AI features. Unset ⇒ they return error bubbles; the rest of the app works. Optional for `openai-compatible`, where a local server often needs none. |
| `AI_MODEL` | per provider | app | Alias: `CLAUDE_MODEL`. Defaults: `claude-opus-5`, `mistral-medium-latest`, `gpt-5`; required for `openai-compatible`. |
| `AI_BASE_URL` | per provider | app | API root, up to and including `/v1`. Preset for `mistral` and `openai`; required for `openai-compatible`; rejected for `anthropic`. |
| `AI_ASSISTANT_NAME` | per provider | app | What the UI calls the assistant ("Chat with …"): `Claude`, `Mistral`, `ChatGPT`, or `the assistant`. |
| `AI_MAX_TOKENS` | `16000` | app | Alias: `CLAUDE_MAX_TOKENS`. Caps thinking **and** reply together, so leave headroom — a tight value truncates the answer. Must be ≥ 1. |
| `AI_QUESTION_MODEL` | *(empty)* | app | Alias: `CLAUDE_QUESTION_MODEL`. Model for question generation only — a small extraction task that a cheaper/faster model (e.g. `claude-haiku-4-5`, `mistral-small-latest`) handles fine. Empty ⇒ `AI_MODEL`. |
| `CLAUDE_EFFORT` | `high` | app | Anthropic only. Reasoning effort for the tutoring chat: `low`, `medium`, `high`, `xhigh`, or `max`. |
| `CLAUDE_QUESTION_EFFORT` | *(empty)* | app | Anthropic only. Effort for question generation only. Empty ⇒ `CLAUDE_EFFORT`. |
| `DISABLE_QUESTION_PREGEN` | `false` | app | Opt out of the nightly question pre-generation (overnight API spend). Cards then always generate questions live. |
| `AI_PREGEN_INTERVAL` | `1s` | app | Gap between requests when pre-generation runs sequentially (every provider but Anthropic). A Go duration: `500ms`, `2s`. |
| `QUESTION_PREGEN_HOUR` | `3` | app | Local hour (0–23) at/after which the nightly batch runs. Local time, so `TZ` applies. |
| `ENABLE_PUBLIC_REGISTRATION` | `false` | app | When off, create users with `-create-user`. |
| `COOKIE_SECURE` | `true` | app | Set `false` only when serving plain HTTP. Local dev only — `tailscale serve` provides HTTPS. |
| `DISABLE_RATE_LIMITING` | `false` | app | Dev only. |
| `TZ` | `UTC` | container, app | SM-2 due dates use local-midnight day boundaries, so this decides when a card becomes due. Set it to your users' timezone. Also honoured from `.env` locally: `config.Load` runs before anything resolves `time.Local`, so a `TZ` set there still applies. |

Booleans are parsed strictly: only the literal string `true` enables them, anything else is false.
`PORT`, `AI_MAX_TOKENS` and `AI_PREGEN_INTERVAL` fail startup with an error if they are set but
unparseable, as do the effort variables when set to anything outside the five levels, an unknown
`AI_PROVIDER`, and a provider missing the base URL or model it needs. Where both an `AI_*` variable
and its `CLAUDE_*` alias are set, the `AI_*` one wins.

### AI providers

The prompts were written for Claude, and Anthropic is the default and the best-supported provider:
it alone gets prompt-cache breakpoints, adaptive thinking with `CLAUDE_EFFORT`, and the half-price
Message Batches API for the nightly question pre-generation. Every other provider goes through one
OpenAI-compatible client (`POST {AI_BASE_URL}/chat/completions`, standard library only), so
anything that speaks that API works:

```bash
# Mistral
AI_PROVIDER=mistral
AI_API_KEY=...
# AI_MODEL=mistral-medium-latest
# AI_QUESTION_MODEL=mistral-small-latest

# A local Ollama (no key needed)
AI_PROVIDER=openai-compatible
AI_BASE_URL=http://localhost:11434/v1
AI_MODEL=qwen3
AI_ASSISTANT_NAME=Qwen
```

What changes off Anthropic: the provider caches prompts automatically (if at all) instead of at the
app's breakpoints; reasoning models think at their own default effort, and their thinking (Mistral's
`thinking` chunks, a leading `<think>` block) is dropped from the reply; and the nightly
pre-generation runs as ordinary requests one at a time, `AI_PREGEN_INTERVAL` apart, at full price.
That run stops early if the provider rate-limits it or rejects the key, and keeps whatever it had
already generated.

The version shown in the sidebar is deliberately **not** configuration: it is embedded from the
root `VERSION` file at build time, so it cannot disagree with the binary it labels. See
[docs/VERSIONING.md](docs/VERSIONING.md). Earlier revisions read an `APP_VERSION` variable; a
leftover `APP_VERSION=` in an old `.env` is now ignored.

The four "local `go run` only" variables at the bottom of `.env.example` (`PORT`, `DB_PATH`,
`COOKIE_SECURE`, `DISABLE_RATE_LIMITING`) must stay commented out in the container's env file: the
Quadlet unit passes every line through, so an uncommented `DB_PATH=./dev.db` would point the server
away from its volume.

`.env` parsing is deliberately minimal: `KEY=VALUE`, blank lines and `#` comment lines skipped, an
optional `export ` prefix stripped, and the split on the first `=` only. Values may be wrapped in
single or double quotes (escapes are interpreted inside double quotes). There is **no inline-comment
stripping** — an unquoted value runs to end of line, so `NUM=4000 # note` yields the literal
`4000 # note` and a startup error rather than silently truncating. Quote any value containing `#`.
Podman's env-file reader, by contrast, takes values literally and keeps the quotes, so keep values in
the container's copy unquoted.

## Deployment

The intended deployment is **one rootless Podman container run by systemd through
[Quadlet](https://docs.podman.io/en/latest/markdown/podman-systemd.unit.5.html)**, listening on
loopback only, with **`tailscale serve`** in front of it providing HTTPS on your tailnet. The unit
file is [`deploy/cadence-cards.container`](deploy/cadence-cards.container).

```bash
podman build -t localhost/cadence-cards .
mkdir -p ~/.config/containers/systemd
cp deploy/cadence-cards.container ~/.config/containers/systemd/
install -m 600 .env.example ~/.config/containers/systemd/cadence-cards.env   # fill in AI_API_KEY, TZ
systemctl --user daemon-reload                 # Quadlet generates cadence-cards.service
systemctl --user start cadence-cards
loginctl enable-linger "$USER"                 # once: keep user services running after logout
tailscale serve --bg 3000                      # https://<host>.<tailnet>.ts.net → 127.0.0.1:3000
```

A Quadlet unit has no `enable` step: the `[Install]` section is applied at generation time, so the
service starts at boot once it has been through `daemon-reload`. For a rootful install, put both
files in `/etc/containers/systemd/` and drop `--user`.

The unit publishes the port on `127.0.0.1` only, keeps the database in the named volume
`cadence-data`, drops every capability, sets `no-new-privileges`, and declares the health check on
`GET /api/health` (`podman healthcheck run cadence-cards`, or watch `podman ps`). The health check
lives in the unit rather than the `Containerfile` because Podman builds OCI-format images, which
have no `HEALTHCHECK` instruction.

**Upgrading** is a rebuild and a restart; migrations run at startup:

```bash
git pull
podman build -t localhost/cadence-cards .
systemctl --user restart cadence-cards
journalctl --user -u cadence-cards -n 20       # startup line shows the new version
```

### What `tailscale serve` provides — and what any other front end must

- **TLS.** The app sets `Secure` session cookies by default, so it has to be served over HTTPS or
  logins won't stick. `tailscale serve` does this with a certificate for your `ts.net` name.
  (Serving it over plain HTTP means setting `COOKIE_SECURE=false`, which you should not do on a
  shared network.)
- **The browser's `Host` header, unchanged.** CSRF protection compares `Origin` against `Host` on
  every non-GET request; a rewritten `Host` makes every form submission fail with
  `403 Cross-origin request rejected`.
- **`X-Forwarded-For`.** The app keys rate limiting and login lockouts on the **rightmost** entry of
  that header. `tailscale serve` replaces it with the tailnet peer's address; a proxy that appends
  (nginx's `$proxy_add_x_forwarded_for`) puts the address it saw last. Without it every request
  appears to come from the proxy, and three bad logins lock out everyone. `X-Real-IP` is ignored —
  `tailscale serve` passes a client's own value straight through.
- **Sole access to the port.** Anything that can reach port 3000 directly can write its own
  `X-Forwarded-For` and pick its own rate-limit bucket, which is why the unit binds `127.0.0.1`.
  Exposing the app publicly with `tailscale funnel` works the same way, but turns those lockouts
  into your only defense against the internet — keep `ENABLE_PUBLIC_REGISTRATION=false` if you do.

### First user

With public registration off (the default), create the account inside the running container (`-it`
because it prompts for a name and password):

```bash
podman exec -it cadence-cards cadence -create-user you@example.com
```

Same for a forgotten password, and for listing the accounts:

```bash
podman exec -it cadence-cards cadence -reset-password you@example.com
podman exec cadence-cards cadence -list-users
```

To check which release an image contains, without starting the server or touching the database:

```bash
podman run --rm localhost/cadence-cards -version
```

### Data and backups

The SQLite database lives at `/data/cadence.db` in the `cadence-data` volume. There is nothing else
to back up — no uploads, no external state.

`cadence -backup` writes a consistent snapshot to a path, or to stdout with `-`. It is safe to run
against the live server, so it suits a cron job or systemd timer:

```bash
podman exec cadence-cards cadence -backup - > cadence-$(date -u +%Y%m%dT%H%M%SZ).db
podman exec cadence-cards cadence -backup - | gzip -9 > cadence-$(date -u +%Y%m%dT%H%M%SZ).db.gz
```

The snapshot is taken with `VACUUM INTO` inside a read transaction, so it neither blocks the server
nor is blocked by it, and — the part that matters — it reads *through* the write-ahead log, so
commits that haven't been checkpointed yet are included. It comes out as one compacted file with no
`.db-wal`/`.db-shm` sidecars, so restoring it is a single move. **Copying `cadence.db` on its own
from a running container is not a backup**: most of a busy database can be sitting in the WAL, and
the copy will open cleanly while missing it. (With the container *stopped*, a plain file copy is
fine.)

**Never add `-t` to that command.** A TTY merges the container's stderr into stdout and translates
line endings — silently corrupting the file. Without one the two streams stay separate, which is
what makes it safe for the snapshot to own stdout while log output goes to stderr. The command exits
non-zero on any failure, having verified the snapshot with `PRAGMA quick_check` before handing it
over.

Passing a path instead of `-` writes the file inside the container. With the service stopped, run
the same thing in a throwaway container against the volume:
`podman run --rm -v cadence-data:/data localhost/cadence-cards -backup /data/snapshot.db`.

Snapshots contain bcrypt password hashes and session tokens: store them mode `0600`, and keep a copy
somewhere other than this host — a backup on the same disk isn't one.

#### Restoring

The obvious `podman cp backup.db cadence-cards:/data/cadence.db` is wrong twice over. It leaves the
*old* `cadence.db-wal` beside the new file, which SQLite replays on the next start, corrupting the
restore; and the copied file is not owned by the app's uid 10001. Streaming it in on stdin avoids
both, since every file is created inside a container running as that user:

```bash
systemctl --user stop cadence-cards            # Quadlet removes the container; the volume stays
gunzip -c cadence-backup.db.gz | podman run --rm -i -v cadence-data:/data --entrypoint sh \
    localhost/cadence-cards -c '
    set -e
    cat > /data/restore.tmp
    rm -f /data/cadence.db /data/cadence.db-wal /data/cadence.db-shm
    mv /data/restore.tmp /data/cadence.db
'
systemctl --user start cadence-cards
podman exec cadence-cards cadence -backup - > /dev/null   # proves it opens and reads end to end
```

Use `cat cadence-backup.db` in place of `gunzip -c` for an uncompressed snapshot.

Expired sessions and stale rate-limiter entries are cleaned up automatically every hour; no cron
job or maintenance task is needed for those.

## How it's built

- **Go** backend on the standard library's `net/http` (Go 1.22+ route patterns) — no web framework.
- **HTMX** frontend: vendored `htmx.js` (unminified), ~260 lines of hand-written vanilla JS, hand-written
  CSS. Pages and fragments are rendered server-side by `html/template`.
- **SQLite** via the pure-Go driver `modernc.org/sqlite` — no CGo, one data file, WAL mode.
- **Zero NPM dependencies and no frontend build step.** `web/templates` and `web/static` are
  embedded in the binary with `go:embed` (which does mean editing them requires a rebuild).
- **One container**, based on Fedora 44 and run by Podman under systemd (Quadlet), as a non-root
  user with all capabilities dropped.
- **Strict CSP** with no `unsafe-inline` and no `unsafe-eval`, which is why there are no inline
  `<script>` tags, no `style=` attributes, and no `hx-on:*` handlers anywhere — all client behavior
  is declarative htmx attributes or delegated `data-*` listeners.

## Development

```bash
go test ./...        # pure logic, store, and httptest handler tests
go vet ./...
gofmt -l .           # must print nothing
```

The test suite also runs inside the container build, so a failing test fails the image build.

Once `DB_PATH` and `COOKIE_SECURE` are uncommented in your `.env`, a bare `go run ./cmd/cadence` is
enough; inline variables remain handy for one-off overrides (`AI_MAX_TOKENS=99 go run
./cmd/cadence`).

```
VERSION               release number, embedded into the binary by version.go
cmd/cadence/          entrypoint (+ -version, -create-user, -reset-password, -list-users, -backup CLI)
internal/config/      env configuration
internal/sm2/         SM-2 algorithm (pure, with its tests)
internal/yamlio/      YAML export/import
internal/store/       all SQLite access; migrations in store/migrations/
internal/ratelimit/   in-memory request + login-failure limiting
internal/markdown/    goldmark wrapper (raw HTML escaped)
internal/claude/      prompt building + provider backends (Anthropic SDK, OpenAI-compatible)
internal/server/      handlers, middleware, template rendering
deploy/               Quadlet unit for running the container under systemd
web/templates/        html/template layouts, pages, HTMX fragments
web/static/           htmx.js (vendored, unminified), app.css, app.js, favicon
web/VENDOR.md         provenance + checksums for the vendored assets (the lockfile we don't have)
```

## License

[MIT](LICENSE) © 2026 Sean Alexandre
