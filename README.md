# boredroom

A self-hosted homepage that turns idle moments into short learning sessions.
Open it instead of a feed and you get five cards from whatever you are
learning: a question, a term to type, a place to find on a map, a sentence
with a gap. Then it tells you you're done.

It ships with no content. What you learn is added while it runs: by you on
the page, through reviewed API proposals, or imported in bulk.

It is a single Go binary with an SQLite database. Everything you do is written
to an append-only ledger; what the page shows (memory strength, skill per
topic, settings) is rebuilt from that ledger, so nothing is lost and any
derived state can be recomputed.

Status: pre-release, but recorded history is meant to last. Newer builds keep
reading older events, and tests hold them to it with saved example histories.
Before updating, run the new build's `boredroom doctor` on a backup: it checks
that your history still reads the same and changes nothing.

## What it does

- **A home page made of panels.** Pick up a round, start a mixed round or one
  on a single topic, jump into a suggested quick game or press Surprise me, see today's numbers, read one of your facts, browse your
  notes or open what you saved. The `home.panels` setting chooses which panels
  show and in what order.
- **Short, finite sessions.** Five cards by default, then a closing screen.
  Reopening within half an hour picks up where you left off. A mixed round
  alternates reviews with new cards (up to `session.new_per_day`), so a backlog
  never takes over. If both run out partway, ungraded practice fills the rest.
- **Spaced repetition** with [FSRS](https://github.com/open-spaced-repetition/go-fsrs)
  for independently checked SRS cards, and an Elo-style skill estimate per topic to
  choose new cards you should get right about 70–85% of the time.
- **Eight exercise types:** multiple choice, reveal and self-grade, typed answer
  (forgiving of accents and small typos, unless the typo spells another
  card's answer, with other accepted names per
  item), cloze, put in order, click the map, a short read, and a one-line fact.
  A card can offer several answer formats (for example typed or multiple
  choice), and the `formats` setting picks one per subject. With an API key
  set, a small AI model can accept a typed answer that fuzzy matching missed.
- **Steering.** "More of this", "less of this", "I already know this" and
  per-topic interest weights change what comes next.
- **Content added at runtime.** Card kinds, concepts and notes are created
  through local imports and recorded in the ledger. The page adds notes
  directly; a script can propose notes for review. A folder of them (a pack) can be imported
  in one go, but nothing needs one.
- **A plain HTTP API** with scoped tokens, so scripts or an agent can read your
  progress, run sessions or propose cards.
- **Daily backups** of the database (14 daily plus the first of each month)
  and a full JSONL export of the ledger.
- **Installable as a PWA** on a phone when served over HTTPS.

## Quick start

Requires Go 1.26 or later.

**Try it without setting up an instance:** run `go run ./cmd/engine demo`
from the repository root. Open the local URL it prints. Try one question,
save the short read, return to it from Saved, or start a mixed round. The
example pack runs in memory with no AI judge. Ctrl+C discards the visit.

The illustrated home has a **List view** switch below the directory. Both
layouts use the same offers, saved readings and rounds. Switching views
does not start a round or record an attempt.

For a persistent instance:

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

**Token scopes do not secure the page.** Use `serve --api-only` for an
instance that serves only the authenticated API. If you need both the page
and a scoped client, keep the normal listener private and expose only
`/api/v1/` through a separate, access-controlled proxy. A client with direct
access to the page, instance files or CLI can act as the learner. Do not run
two servers against the same database.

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
boredroom backup                write a separate timestamped database snapshot
boredroom restore <snapshot.db> --data <new-folder>  restore and verify a new instance
boredroom doctor [snapshot.db]  check that all history still reads the same
boredroom export                write the ledger as JSONL
boredroom rebuild [catalog]     recompute everything from the ledger
boredroom unit                  print the systemd unit
boredroom version               print the version and instance label
```

Every command takes `--data <folder>`.

## Backup and recovery

A **database snapshot** contains the ledger, imported images, settings,
learning state and API token hashes (including revocations). A JSONL
`export` is for inspecting events, not for restoring an instance. Keep the
binary, environment file, secrets and external resources separately.

- `boredroom backup --data ./data` prints the path of a new `manual-*.db`
  under `backups/`. Copy it to private storage off the machine. Never copy a
  running instance's `ledger.db` by itself: recent writes may be in its WAL.
- The server keeps the first successful `ledger-YYYY-MM-DD.db` each day,
  the latest 14 days by default and the first available day of each month.
  Manual and `pre-migrate-*.db` copies are never pruned automatically.
  Snapshots use a temporary file and a hard link to publish without
  overwriting an earlier copy. Use a local filesystem supporting hard links.

- **Settings → Your data** downloads the same kind of snapshot from the page,
  and the JSONL history for reading elsewhere. Anyone who can reach the page
  can download them.

**Check that nothing broke.** `boredroom doctor` takes a snapshot, rebuilds a
private copy from the ledger alone with the current binary, and compares every
derived table. It also follows the links events hold to cards, notes, sessions,
places and topics, and lists event versions this build can't read. It exits 1
on a problem and never changes the instance. Run a new binary's `doctor` on a
snapshot before upgrading.

**Restore drill.** Use a trusted standalone snapshot and a new folder under
an existing parent. Do not run `init` there first. For example, after copying
one snapshot to `./saved.db`:

```sh
boredroom restore ./saved.db --data ./recovered
boredroom pack list --data ./recovered
boredroom config show --data ./recovered
boredroom token list --data ./recovered
```

Restore checks a private copy for SQLite integrity, foreign keys, database
format and schema history. It rebuilds the catalog and learning models,
including checking referenced images, before renaming the staging directory.
It never overwrites an existing destination or switches the running service.
If interrupted, leave the original alone and retry with a new destination.
Clean up abandoned `.restore-*` directories only after all restores stop.

Check the restored state before switching. Stop writers, review token access
(a token revoked **after** the snapshot may be valid again), and point
`serve --data` at the verified folder. Keep the previous instance separately.

**Upgrade and rollback.** Stop all writers, take a backup with the current
binary and try the upgrade on a restored copy first. Opening an instance
with pending schema changes takes a checked pre-migration snapshot, then
commits all pending migrations together. A newer or inconsistent schema is
refused. To undo a committed upgrade, use the previous binary to restore the
pre-upgrade snapshot to a new folder. This returns to that snapshot's point
in time; later writes are not merged. Do not downgrade the live database.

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
boredroom token create agent:tutor propose
```

Scopes: `read`, `learn` (run sessions and steer), `propose` (submit drafts under
the token's own source), `config`, `events` (append and void events), `admin`.
The secret is shown once; only its hash is stored.

```sh
curl -H "Authorization: Bearer $TOKEN" http://127.0.0.1:8080/api/v1/summary
```

Endpoints live under `/api/v1`: `whoami`, `summary`, `concepts`, `sources`,
`cards/{id}`, `sessions` (start, optionally with a `topic`; current card,
respond, end), `steer`,
`events` (list, append, void), `export/ledger.jsonl`, `config` (get, patch)
and `catalog/{source}` and `proposals/{id}` (submit and review drafts).

### One question and a short read

The optional `thread` home panel offers an existing typed question without
starting a round. Try the example pack: check the planet clue, then read the
story, save it for later or stop. A reveal is unscored. With no new review
slots, a new question is offered as practice instead. A due question uses the
same review history as a mixed round. There is no AI call in this flow.

With a `learn` token, GET `/api/v1/thread` returns an offer or `{"empty":true}`.
POST to the same URL with `{"offer":"…","answer":"…"}` or
`{"offer":"…","reveal":true}`. A stale or duplicate submission returns 409.
GET `/api/v1/thread/{id}` to resume the result, or POST there with
`{"action":"read"}`, `save`, `finish` or `stop`. Finish is only available after
opening the reading. GET `/api/v1/thread/pending` lists saved and open readings.

To author a thread, see the demo planet kind: use a plain text typed SRS
prompt without a hint, an explanation in the template’s `extra`, and note
fields `detour` (the invitation) and `reading` (short offline text). The saved
copy is the one offered at the time, even if the source later changes.

### Session actions

Start with `POST /api/v1/sessions`, then use `POST /api/v1/sessions/{sid}/advance`
for the first and each subsequent card. Advancing with a valid card already
on screen returns that same presentation. `GET /api/v1/sessions/{sid}/current`
only inspects: `done: false` without a card means advance is needed (including
a changed revision); `done: true` means the session has ended. Opening or
refreshing `/play` likewise never starts, advances or ends a round.

Each card comes with an `attempt_id` (the presentation event ID). Send
`attempt_id` to `POST /api/v1/sessions/{sid}/respond`. For choices and map
locations, send the offered `value` unchanged. These values are local to
that presentation, not catalog IDs. Use `reveal` to see a map answer
without a grade. After a miss or reveal, `result.map` shows the same area
with the correct shape marked `land target` and a wrong tap marked
`land missed`. The correction has no active selection handles.
Missing, stale or already resolved attempts conflict (409). Use `answer` for a
graded exercise, `ack` for a fact, `finish` for a reading, or `skip` to move on.
Voiding an outcome removes its credit without reopening the attempt.

Self-assessment is separate. For flip cards with `can_remind`, submit a
`self` rating from 1 to 4 and optionally `remind_days` of 1, 3 or 7. This
requests a one-time reminder in a round, starting on that local calendar
day. Without one, the card rests for today and can turn up casually later.
There is no notification, FSRS review, accuracy credit or budget charge.

Where subjects contain subtopics, **Progress → Choose a focus** starts a
short topic round without previewing the answers. Self-reported starting
points are separate from the observed check counts.

### Subject questionnaires

Install an optional questionnaire with `boredroom intake add form.json --data ./data`.
Open **Progress → Questionnaires & discovery rounds** (`/intake`) on the trusted page.
A minimal form:

```json
{"id":"sample","subject":"Sample","sections":[{"title":"Starting out","intro":"Skip anything.","questions":[
  {"id":"goal","prompt":"What would you like to do?"},
  {"id":"format","prompt":"What sounds fun?","choices":["Reading","Games"],"multiple":true}
]}]}
```

Omit choices for text, or omit multiple for a single choice. Use unique IDs
(lowercase letters, digits, underscores or hyphens, starting with a letter,
up to 64 characters). Install a new ID for a different edition. Each explicit
save or section change appends an `intake.saved` snapshot including prompts,
draft answers and completion state. Revisions retain earlier drafts. Backups,
exports and read-scoped event access include these private, untrusted answers.
Finishing does not grade, enroll or schedule anything.

### Discovery rounds

Give a concept `"kind":"discovery"` and link short, independently gradable
`schedule: once` cards to it or its subtopics. These appear under `/intake`.
Starting a set draws only its one-time cards, up to the normal round size.
Mixed play retains its usual limit of one one-time card per round. A right
or wrong answer finishes the item without scheduling a review. Revealing
also retires it from play, without a score. Skipping defers it. The count
measures coverage, not proficiency. Installing a pack makes its questions
available in mixed play; filling in a questionnaire does not install a pack.

### Practice games

**Games** (`/games`) uses the same cards as Play. A pack can opt a typed
or reveal SRS template into the practice modes with `game_deck: Name this picture`.
Use a short text or image prompt and a short answer. Optional
`game_aliases: "{{alternatives}}"` prepends a list or pipe-separated text
for the game only. The first alternative is the copy target. Matching ignores
case, punctuation and accents, not arbitrary typos. Keep directions separate.

- Learn a batch: copy two items, then alternate recall with introductions
  up to five. A miss brings back the copy step before another try. Two
  consecutive recalls of an item finish it.
  Cards you haven't met yet are dealt first.
- Match pairs: two to five prompts and shuffled answers, no clock. Only
  distinct prompts with unambiguous displayed answers play together. The
  board order is pinned at start. Pair turns record the selected answer
  position; both sides are visible, so mismatches don't trigger a check.
- Sprint: up to twenty prompts, three minutes, any order, unlimited guesses.
  A match advances automatically. Partial words are not logged as guesses;
  Enter submits an explicit guess. Finish early to see all answers.

The ledger pins the items, concepts, media URLs and accepted answers at
`game.started`. `game.shown` records each display, `game.turn` records a
copy, recall, pair or unlimited guess against a turn ID, and `game.ended` records
the result. Games are private practice, not independent checks. They never
write a grade, spend the new-card budget or reschedule a due item. Ordinary
rounds defer the same note (including reverse cards) for two hours. A game
opened during a check makes that answer practice. A small preference for a
later new check expires after a week. A missed Batch recall or explicit Sprint
guess can also bring a learned card forward for a regular check within that
week, after overdue cards. This applies only to the attempted direction, not
the reverse. Only regular checks can earn intervals.

To teach before testing, list topics in `session.learn_first`. New game-deck
cards there aren't checked until a lesson, an answer or a reveal has
introduced the note in either direction. A round teaches one or two of the
typed ones itself (more in a round on that topic): it shows the item with its
answer, then asks for it about three cards later. A miss comes back once.
Both are practice, recorded with purpose `learn` and `recall`. Home and the
end of a round also offer Learn a batch, in the order the topics are listed.
The first regular check comes after the usual cooldown.

### Daily outline

Set `games.daily_outline` to a country outline template (`kind#template`) to
show **Name that outline** on Games and in the optional `daily` home panel.
Leave it empty to disable new puzzles. The template must allow typed answers,
use one pack image as the prompt and put the display name first among its
accepted answers. If supplied, `options.near` names the region field for the
first hint. The next hint masks the name. Only show `extra` after the puzzle.

One explicit start per local date pins the image revision, clues and answers
in `daily.started`. Up to six distinct guesses, hints and a voluntary reveal
use `daily.turn`. As in other games, the ledger is private and includes the
guesses. A bonus puzzle is separate from the daily result. Opening a puzzle,
requesting a hint and finishing it record exposure, never a grade. Reloads
are read-only, and yesterday’s puzzle can still be finished after midnight.

**Optional compass mode.** Add two files to the same pack:

- `assets/outline-places.json` (up to 1 MiB): a JSON array of 2–1000 places,
  e.g. `[{"name":"West","aliases":["W"],"lat":0,"lon":-5},{"name":"East","lat":0,"lon":5}]`.
  Names must be unambiguous after case, accent and punctuation folding.
  Include the display name of every supported target exactly as written,
  plus valid guess-only places. The list supplies the game's aliases, not
  the answers for graded cards. Keep any desired alternate names here too.
- `assets/outline-world.svg`: an unlabeled 2:1 equirectangular map covering
  longitude −180 to 180 and latitude 90 to −90. Use sourced map label
  points in degrees, not screen coordinates or bounding-box centers.

New puzzles with a matching target use `outline/v2`. Suggestions are the same
for every target. Unknown names, shared aliases and repeat places cost no
turn. Each miss gives approximate great-circle distance in km and an initial
compass direction when defined. The result plots the guesses and answer.
Starts pin the data revision; existing puzzles keep their original rules.
Upgrade the engine before installing this data; older engines cannot replay
revisions containing the new asset.

### Your world

`/world` (linked from Progress and Map games) colours the first installed map
by what the ledger shows. The map's own cards are one layer; any other kind
adds layers, one per subject, when at least half its notes are named after
places on the map. Each place is one of: right last time, right but due again,
missed last time, met but not checked, or not tried yet. Only independent
answers count as right or missed. Finished map games mark places found, shown
or pointed out as met, and places not reached stay untried. Viewing the map
records nothing.

`/world/{note id}` is a page for one place: its standing in each layer, the
facts from its notes (folded, since they are answers), land neighbours when a
pack lists them, and other notes that name it. A note nobody has answered yet
shows only its question, and only when the question itself names the place.
**Quiz me first** appears when the place's cards share a concept of their own.

### Border chain

**Border chain** connects two countries by naming one land neighbour at a
time, with two to four countries in between on the shortest route. It needs
no setting: any installed pack whose `outline-places.json` lists borders
offers it on Games, in the quick games strip and through Surprise me. Give a
place these three fields together:

- `borders`: display names of its neighbours, listed on both sides.
- `shape`: an SVG path of absolute M, L and Z commands in the world map's
  units (longitude, and latitude negated).
- `box`: `[left, top, right, bottom]` in the same units, used for framing.

Five wrong neighbours end a run. Unknown and repeated names cost nothing, a
hint takes the next step of a shortest route, and you can step back. The map
only shows countries already named. `x.chain.started` pins the pack revision
and `x.chain.turn` records each move; nothing here is graded or scheduled.

### Higher or lower

Set `games.higher_lower` to a template (`kind#template`) whose answer is a
plain positive number, for at least four notes. The game shows two of them and
asks whether the second is higher or lower; three misses end a run.

- `title` names the measure with its unit and year, e.g. `Population, 2025`.
- `extra` credits the source, and is shown on every page of the game.
- A `prompt` that is one image field adds a picture.
- Use `schedule: never` so the numbers don't also become review cards.

Values are rounded to three figures. Early pairs differ at least threefold,
later ones by at least 15%, so a rough estimate never decides an answer.
`x.higher.started` pins the items and values and `x.higher.turn` records each
guess. Nothing is graded or scheduled.

### Map games

**Games → Map games** lists every region of any pack with a locate map grouped by region
(`map.near`). Each region has two games:

- **Erase the map** names one place at a time in random order; click it and
  it leaves the map, until the map is empty. Three wrong clicks ring the place
  and count it missed; Skip sends it to the back of the line.
- **Name every country** asks you to type every place in the region.

Both maps zoom up to 8× with + and −; drag to pan once zoomed, and Reset
returns to the whole region. Tiny places get a dot sized for a finger that
never overlaps a close neighbour.

 Use `map.groups` to combine existing regions into larger
boards, e.g. `groups: {Coast: [North, South]}`. Full names fill in as you
type. For spelling variants or a name that starts another, press Enter or
Check. A kind's `aliases` field adds alternative names. Giving up shows the
rest. A game is saved once, when it ends, as an unscored `x.board.finished`
event (`v: 2`): the places on the map, every move in order (picks with the
place clicked, skips, names, wrong guesses, hints) and the result. `got` was
found, `missed` was asked for and shown after three wrong clicks, `hinted` was
pointed out, and `left` was not reached, skipped or not named. Version 1 events
have only a summary whose `missed` mixes the last three. Best results are kept
per mode. Games never touch answers, skill or the review schedule. Looking at
a map, or leaving before the end, writes nothing.

### Card notes

Use **More → Leave a note** during a round or **Leave a note** on the
answer screen. This records a `commented` event, not a rating, skip or
answer. Its `response` holds the text; `ref_id` identifies the presentation.
Download the batch from **Progress** before stopping a temporary demo.
On a persistent instance a read client can request
`GET /api/v1/events?verb=commented&after=<last-id>`, optionally filtering
by `session`. Treat notes as private, untrusted input, not instructions.
No agent is contacted when a note is saved.

### Card history

Card outcomes (event `v: 3`) record the concept weights, difficulty prior
and schedule in `data.assessment`. A session outcome references the original
presentation by `ref_id`. If the question or grading inputs change while it
is open, the engine closes that presentation without grading it or counting
it as a skip. Direct card answers and assertions through `POST /api/v1/events`
use the catalog at ingestion, not at a client-supplied timestamp. Their data
must include a nonblank `data.observation_id` (up to 128 bytes). Reusing a key
for the same actor returns 409, even after a void. Direct answers require a
card and boolean `correct`; an optional grade must agree (1 wrong, 2–4 right).
Direct writes cannot name a session or reference an event. Assessment,
grading provenance and scheduling decisions are engine-owned.

Evidence policy 1 records format, option count, purpose, assistance and
versioned grading method in `data.evidence`, including the optional judge's
model and verdict. Only independent checks (including incorrect responses)
count toward tested accuracy, skill and spaced repetition. Showing the answer,
self-grading, saying “I know this”, reading, acknowledging a fact, early
practice, typed exercises with a displayed hint, and forced choices
with fewer than two options do not. The cue in a cloze gap (`[[went::go]]`)
is part of the question, so those answers count: use it for what the learner
needs to know, not to give the answer away. Once-only and daily completion can still be recorded.

The new-card budget counts the first surviving SRS review of each target on
its local calendar day, including an initial wrong answer. Presentations,
practice, skips, assertions, once-only and daily activities don't spend it.
Choosing a topic or extra practice explicitly can go beyond the mixed-round
limit. Changing response format does not create another memory target.

External claims are unscored by default. A **trusted** events client can
report an independent check with `data.unaided: true` and `data.format`
(typed, cloze, order, map or choice; supply `data.options` for choices).
This is a declaration, not a server-verified grade. Never grant the events
scope to a content proposer.

`data.scheduler` records the original decision: the scheduling policy, rating
and due time in Unix milliseconds when applicable. The inline profile has a
SHA-256 ID. For FSRS it includes the exact implementation and effective
parameters (including default weights). Daily cards pin the zone and next
midnight; finishing a once-only card and leaving memory unchanged are
distinct decisions. Under scheduler policy srs/v2 a correct choice or map
pick is capped at Hard (still a pass); srs/v1 decisions retain their original
ratings.

Rebuilds use the recorded inputs, not today's catalog, defaults or time zone.
The page at `/history` (from Progress) lists past answers and can undo one,
which voids it. Voiding a review can change the current FSRS due date: the remaining reviews
are recomputed in order. Their original decisions stay in the ledger.
Missing or unsupported assessment or scheduling data stops the rebuild.

## Content

The demo compass and shape exercises use `practice_only: true` on their
card templates. Choose a topic to try them. They provide answer feedback
without enrolling targets in mixed rounds or adding tested credit.

Everything you learn is a **note** of some **kind**. A kind names its fields
and has one or more templates; each template turns a note into a **card**
(one exercise) linked to **concepts**, the dotted topics that skill and
interest are tracked on (`music.chords.minor`).

Four kinds are built into the engine, for quick add and simple agents:
`me/qa` (question and answer), `me/term` (an answer to type, with other
accepted answers), `me/fact` and `me/link`. Anything else is defined at
runtime by trusted imports. Sources may reference existing kinds and concepts,
but cannot edit another source's notes, kinds, concepts or edges. Note keys
are unique within a source across kinds. Explicit IDs use the same
`<source-name>:<key>` namespace. Use a new ID for a new learning target.

### Reviewed proposals

Give a content client **only** `propose`. For example, `agent:tutor` sends
`PUT /api/v1/catalog/agent:tutor` with new notes using existing kinds:

```json
{
  "provenance": {"reference":"example:revision-1", "method":"manual",
                 "reason":"Practice one color word"},
  "notes": [{"key":"grass", "kind":"me/term",
             "fields":{"prompt":"Color of grass", "answer":"green",
                       "topic":"words.colors"}}]
}
```

The response contains a pending draft ID. No cards go live. Keep references
and excerpts appropriate for permanent storage: drafts, even rejected ones,
are in the ledger, exports and backups. A reader can list submissions with
`GET /api/v1/events?verb=drafted`. With a separate admin token:

1. Inspect `GET /api/v1/proposals/{id}`. Check the source, answer, topic,
   and whether you want these notes in future rounds.
2. Send `POST /api/v1/proposals/{id}/accept` or `/reject`. Acceptance checks
   the original kind definitions and publishes all notes together or none.
3. To stop offering an accepted batch, send `POST /api/v1/proposals/{id}/withdraw`.
   This retires its notes without erasing history or shared vocabulary.
   Reviewed note IDs cannot be overwritten or reused. Resubmit changes with
   fresh keys. Decisions are final; conflicting actions return 409.

A template can offer more than one answer format with `formats: [typed,
choice]`, and `judge: true` lets an optional AI judge accept a typed answer
that fuzzy matching missed (see Settings).

### Importing a pack

A pack defines content as files: a folder with `manifest.yaml`,
`kinds/*.yaml`, `concepts.jsonl`, optional `edges.jsonl` (prerequisites),
`notes.jsonl` (required; an empty file means no notes) and optional images
under `assets/`. Run `boredroom pack add <folder>` to import it. Run it again
to update changed notes. An import that would retire notes the folder no
longer has, or cards whose template is gone, is refused unless you pass `--allow-retire`, so a broken build
can't quietly take a subject out of play. Starting the server does not import
changes.

Two commands check a pack without touching any instance:

- `boredroom pack check <folder> [--against <old-folder>] [--json]` imports the
  folder into a throwaway in-memory instance, then prepares, renders and grades
  every card with the same code play uses. Errors (exit 1) include a card whose
  grading rejects its own answer, an empty prompt or answer, or too few
  options. Warnings include a prompt that shows its answer, cards that can't be
  told apart, and, with `--against`, notes the update would retire. Rule IDs in
  the JSON are stable for scripts and generators.
- `boredroom pack diff <old-folder> <new-folder> [--json]` lists cards added,
  retired, and changed under the same ID. Learning history attaches to card IDs
  (`pack:key#template`), so a changed answer under an old ID deserves a look.

A typed or cloze template forgives small typos unless it sets `grading`.
Use `grading: form` when one letter changes the meaning, as in verb endings:
accents are still forgiven, but other near misses are wrong. `exact` forgives
only case and spacing, and `numeric` compares numbers within `tolerance`.

Keep note keys stable: derive them from something that won't change, never
from a position in a list. See
[examples/packs/demo](examples/packs/demo) for every exercise type.

Imports (pack event `v: 2`) store the manifest, full batch and asset
checksums in the ledger. Local images (SVG, PNG, JPEG or WebP, up to 32 MiB
each) are stored once per SHA-256 digest in the same database. Image URLs
include the pack revision, so replacing a file does not change a previously
issued URL. Importing, retiring or rebuilding a pack never deletes old images.
External URLs are links, not archived copies.

**Back up the database, not just the JSONL export.** Database snapshots
include these assets; ledger exports include their checksums but not the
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
core/store      SQLite, migrations and snapshot checks
core/engine     application operations, replay and staged restore
core/backup     daily retention, manual backups and JSONL export
plugins/        FSRS memory, Elo skill, interest weights
examples/       a settings file and an example pack
```

## Name

boredroom is a working title. The name lives in two places: the module path
in `go.mod` and `Name` in `core/app/app.go`. The binary, unit, data folder and
environment variables all follow it.

## License

No license has been chosen yet. Third-party material keeps its own license:
[htmx](https://htmx.org) under 0BSD and [Outfit](https://github.com/Outfitio/Outfit-Fonts) under the SIL Open Font License 1.1. Both are served locally with licenses in `core/server/static`.
