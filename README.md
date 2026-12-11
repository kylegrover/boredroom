# boredroom

A self-hosted homepage that turns idle moments into short learning sessions.
Open it instead of a feed and you get five cards: a flag, a word, a map, a
sentence with a gap. Then it tells you you're done.

It is a single Go binary with an SQLite database. Everything you do is written
to an append-only ledger; what the page shows (memory strength, skill per
topic, settings) is rebuilt from that ledger, so nothing is lost and any
derived state can be recomputed.

Status: first draft. It works end to end on one machine for one person.

## What it does

- **Short, finite sessions.** Five cards by default, then a closing screen.
  Reopening within half an hour picks up where you left off.
- **Spaced repetition** with [FSRS](https://github.com/open-spaced-repetition/go-fsrs)
  for every card you have seen, and an Elo-style skill estimate per topic to
  choose new cards you should get right about 70–85% of the time.
- **Eight exercise types:** multiple choice, reveal and self-grade, typed answer
  (forgiving of accents and small typos), cloze, put in order, click the map,
  a short read, and a one-line fact.
- **Steering.** "More of this", "less of this", "I already know this" and
  per-topic interest weights change what comes next.
- **Packs** of content you can install, upgrade and remove. Four come built in.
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

Then open http://127.0.0.1:8080.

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

## Commands

```
boredroom serve                 serve the page and API
boredroom init                  create the data folder and install built-in packs
boredroom pack list|add|remove  manage packs
boredroom config show|export|import|set|edit
boredroom token create|list|revoke
boredroom backup                back up now
boredroom export                write the ledger as JSONL
boredroom rebuild [catalog]     recompute everything from the ledger
boredroom unit                  print the systemd unit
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
`cards/{id}`, `sessions` (start, current card, respond, end), `steer`,
`events` (list, append, void), `export/ledger.jsonl`, `config` (get, patch)
and `catalog/{source}` (replace a source's notes).

## Packs

A pack is a folder with a `manifest.yaml`, `concepts.jsonl`, optional
`edges.jsonl` (prerequisites), `kinds/*.yaml` (card templates) and
`notes.jsonl` (the facts the templates turn into cards). Install your own with
`boredroom pack add ./my-pack`.

Built in:

| Pack | Contents | Data license |
|---|---|---|
| world-flags | Flags and capitals of 197 countries | Flags: [flag-icons](https://github.com/lipis/flag-icons), MIT. Country data: [Natural Earth](https://www.naturalearthdata.com), public domain |
| world-map | Find countries on a map | [Natural Earth](https://www.naturalearthdata.com), public domain |
| hangul | Korean letters, syllables and first words | Written for this project |
| spanish-a2 | Spanish vocabulary and grammar around level A2 | Written for this project |

The scripts in `tools/` rebuild the generated packs from their sources.

## Layout

```
cmd/engine      the command line
core/ledger     append-only event log (SQLite, ULID ids, no UPDATE or DELETE)
core/catalog    concepts, kinds, notes and cards; pack loading
core/model      projections rebuilt from the ledger
core/session    the session composer
core/exercise   the eight exercise types and answer grading
core/server     the page, the API and the PWA files
core/backup     snapshots and JSONL export
plugins/        FSRS memory, Elo skill, interest weights
packs/          built-in content
```

## Name

boredroom is a working title. The name lives in two places: the module path
in `go.mod` and `Name` in `core/app/app.go`. The binary, unit, data folder and
environment variables all follow it.

## License

No license has been chosen yet. Third-party material keeps its own license:
the pack data listed above (see each pack's manifest) and
[htmx](https://htmx.org) in `core/server/static`, under the 0BSD license.
