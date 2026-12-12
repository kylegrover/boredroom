# boredroom

A self-hosted homepage that turns idle moments into short learning sessions.
Open it instead of a feed and you get five cards from whatever you are
learning: a question, a term to type, a place to find on a map, a sentence
with a gap. Then it tells you you're done.

It ships with no content. What you learn is added while it runs: by you on
the page, by an agent or a script through the API, or imported in bulk.

It is a single Go binary with an SQLite database. Everything you do is written
to an append-only ledger; what the page shows (memory strength, skill per
topic, settings) is rebuilt from that ledger, so nothing is lost and any
derived state can be recomputed.

Status: pre-release. Development databases are disposable. If an older
build's database is rejected, start with a fresh `--data` folder and re-import
your packs and settings. There is no pre-release history conversion.

## What it does

- **A home page made of panels.** Pick up a round, start a mixed round or one
  on a single topic, see today's numbers, read one of your facts, browse your
  notes or open what you saved. The `home.panels` setting chooses which panels
  show and in what order.
- **Short, finite sessions.** Five cards by default, then a closing screen.
  Reopening within half an hour picks up where you left off.
- **Spaced repetition** with [FSRS](https://github.com/open-spaced-repetition/go-fsrs)
  for every card you have seen, and an Elo-style skill estimate per topic to
  choose new cards you should get right about 70–85% of the time.
- **Eight exercise types:** multiple choice, reveal and self-grade, typed answer
  (forgiving of accents and small typos, with other accepted names per
  item), cloze, put in order, click the map, a short read, and a one-line fact.
  A card can offer several answer formats (for example typed or multiple
  choice), and the `formats` setting picks one per subject. With an API key
  set, a small AI model can accept a typed answer that fuzzy matching missed.
- **Steering.** "More of this", "less of this", "I already know this" and
  per-topic interest weights change what comes next.
- **Content added at runtime.** Card kinds, concepts and notes are created
  through the page or the API and recorded in the ledger, so an agent can
  build a whole subject on the fly. A folder of them (a pack) can be imported
  in one go, but nothing needs one.
- **A plain HTTP API** with scoped tokens, so scripts or an agent can read your
  progress, run sessions or propose cards.
- **Daily backups** of the database (14 daily plus the first of each month)
  and a full JSONL export of the ledger.
- **Installable as a PWA** on a phone when served over HTTPS.

## Quick start

Requires Go 1.26 or later.

```sh
make build
./bin/boredroom init --data ./data
./bin/boredroom serve --data ./data
```

On Windows without make, use `.\build.ps1` (or `go build -o bin\boredroom.exe
./cmd/engine`) and run `bin\boredroom.exe` the same way; with no `--data`, data
goes in `%LocalAppData%\boredroom`.

Then open http://127.0.0.1:8080. It starts empty: add your own cards under
"You", or import the small example to see every exercise type:

```sh
./bin/boredroom pack add examples/packs/demo --data ./data
```

## Install on a server

On a Linux host with systemd:

```sh
sudo make install
```

This installs the binary to `/usr/local/bin`, creates a `boredroom` system
user, keeps data in `/var/lib/boredroom`, writes `/etc/boredroom/boredroom.env`
and a hardened systemd unit, and starts the service.

**The page has no login.** Anyone who can reach its address can use it as you.
It listens on `127.0.0.1:8080` by default. To reach it from other devices, set
`BOREDROOM_ADDR` in `/etc/boredroom/boredroom.env` to an address on a private
network or VPN interface, or put a reverse proxy with authentication (and
HTTPS, which the PWA needs) in front of it. Then run
`sudo systemctl restart boredroom`.

`sudo make uninstall` removes the binary and unit and leaves your data.

### Telling instances apart

Set `BOREDROOM_ENV` to a short label such as `dev` or `prod`. It shows as a
badge in the page header and title, and in `boredroom version`, so a test copy
on one machine isn't mistaken for the real one.

### The AI answer judge (optional)

Set `BOREDROOM_ANTHROPIC_API_KEY` in the env file to let a small model (Claude
Haiku 5.5 by default, setting `judge.model`) decide whether a typed answer
that fuzzy matching rejected is still right, such as a different spelling of a
place name. It is asked only for templates with `judge: true`, only for
answers of 80 characters or fewer, and only when the setting `judge.enabled`
is on. Each call sends the question, the expected answers and what you typed.
The key belongs in the env file, never in settings.

## Commands

```
boredroom serve                 serve the page and API
boredroom init                  create the data folder (it starts empty)
boredroom pack list|add|remove  list content sources; import or retire a pack folder
boredroom config show|export|import|set|edit
boredroom token create|list|revoke
boredroom backup                back up now
boredroom export                write the ledger as JSONL
boredroom rebuild [catalog]     recompute everything from the ledger
boredroom unit                  print the systemd unit
boredroom version               print the version and instance label
```

Every command takes `--data <folder>`.

## Settings

Settings are stored as events in the ledger and exported as YAML:

```sh
boredroom config export > settings.yaml
$EDITOR settings.yaml
boredroom config import settings.yaml
```

`boredroom config show --all` lists every key with its default and meaning.
See [examples/seed.yaml](examples/seed.yaml) for a starting point.

## API

Create a token with the scopes it needs:

```sh
boredroom token create script:stats read
boredroom token create agent:tutor read learn propose
```

Scopes: `read`, `learn` (run sessions and steer), `propose` (add cards under
the token's own source), `config`, `events` (append and void events), `admin`.
The secret is shown once; only its hash is stored.

```sh
curl -H "Authorization: Bearer $TOKEN" http://127.0.0.1:8080/api/v1/summary
```

Endpoints live under `/api/v1`: `whoami`, `summary`, `concepts`, `sources`,
`cards/{id}`, `sessions` (start, optionally with a `topic`; current card,
respond, end), `steer`,
`events` (list, append, void), `export/ledger.jsonl`, `config` (get, patch)
and `catalog/{source}` (add or change a source's kinds, concepts and notes).

### Card history

Card outcomes (event `v: 2`) record the concept weights, difficulty prior
and schedule in `data.assessment`. A session outcome references the original
presentation by `ref_id`. If the question or grading inputs change while it
is open, the engine closes that presentation without grading it or counting
it as a skip. Direct card answers and assertions through `POST /api/v1/events`
use the catalog at ingestion, not at a client-supplied timestamp. Their data
must be a JSON object if supplied; `assessment`, `scheduler` and `ref_id` are
reserved.

`data.scheduler` records the original decision: the scheduling policy, rating
and due time in Unix milliseconds when applicable. The inline profile has a
SHA-256 ID. For FSRS it includes the exact implementation and effective
parameters (including default weights). Daily cards pin the zone and next
midnight; finishing a once-only card and leaving memory unchanged are
distinct decisions.

Rebuilds use the recorded inputs, not today's catalog, defaults or time zone.
Voiding a review can change the current FSRS due date: the remaining reviews
are recomputed in order. Their original decisions stay in the ledger.
Missing or unsupported assessment or scheduling data stops the rebuild.

## Content

Everything you learn is a **note** of some **kind**. A kind names its fields
and has one or more templates; each template turns a note into a **card**
(one exercise) linked to **concepts**, the dotted topics that skill and
interest are tracked on (`music.chords.minor`).

Four kinds are built into the engine, for quick add and simple agents:
`me/qa` (question and answer), `me/term` (an answer to type, with other
accepted answers), `me/fact` and `me/link`. Anything else is defined at
runtime. A client with the `propose` scope sends a batch to
`PUT /api/v1/catalog/{source}`:

```json
{
  "kinds": [{"id": "helper/word", "version": 1,
             "fields": {"word": {"type": "string", "key": true, "primary": true},
                        "meaning": {"type": "text"}},
             "templates": {"recall": {"exercise": "typed", "prompt": "{{meaning}}",
                                      "answer": "{{word}}", "concepts": ["words.rare"]}}}],
  "concepts": [{"id": "words", "title": "Words"}],
  "notes": [{"kind": "helper/word", "fields": {"word": "petrichor",
             "meaning": "The smell of rain on dry ground"}}]
}
```

The batch is stored in the ledger, so the catalog can always be rebuilt from
it. A source may only define kinds under its own name (`agent:helper` defines
`helper/...`).

A template can offer more than one answer format with `formats: [typed,
choice]`, and `judge: true` lets an optional AI judge accept a typed answer
that fuzzy matching missed (see Settings).

### Importing a pack

A pack is the same batch as files: a folder with `manifest.yaml`,
`kinds/*.yaml`, `concepts.jsonl`, optional `edges.jsonl` (prerequisites),
`notes.jsonl` and optional images under `assets/`. Run `boredroom pack add
<folder>` to import it. Run it again to update changed notes and retire
removed ones. Starting the server does not import changes. See
[examples/packs/demo](examples/packs/demo) for every exercise type.

Imports (pack event `v: 2`) store the manifest, full batch and image
checksums in the ledger. Local images (SVG, PNG, JPEG or WebP, up to 32 MiB
each) are stored once per SHA-256 digest in the same database. Image URLs
include the pack revision, so replacing a file does not change a previously
issued URL. Importing, retiring or rebuilding a pack never deletes old images.
External URLs are links, not archived copies.

**Back up the database, not just the JSONL export.** Database snapshots
include these images; ledger exports include their checksums but not the
bytes. You don't need the original folder after a successful import. A missing
image or checksum mismatch stops a catalog rebuild without replacing the
working catalog or models.

## Layout

```
cmd/engine      the command line
core/ledger     append-only event log (SQLite, ULID ids, no UPDATE or DELETE)
core/catalog    concepts, kinds, notes and cards; core kinds; pack import
core/model      projections rebuilt from the ledger
core/session    the session composer
core/exercise   the eight exercise types and answer grading
core/judge      the optional AI answer judge
core/server     the page (home panels, play, browse), the API and the PWA files
core/backup     snapshots and JSONL export
plugins/        FSRS memory, Elo skill, interest weights
examples/       a settings file and an example pack
```

## Name

boredroom is a working title. The name lives in two places: the module path
in `go.mod` and `Name` in `core/app/app.go`. The binary, unit, data folder and
environment variables all follow it.

## License

No license has been chosen yet. Third-party material keeps its own license:
[htmx](https://htmx.org) in `core/server/static`, under the 0BSD license.
