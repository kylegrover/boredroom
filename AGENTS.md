# Working on boredroom

Read README.md first: it covers what the engine does, commands, settings, the
API and the code layout.

## Build and test

- Go 1.26+ (version in `go.mod`).
- Linux/macOS: `make build`, `make test`, `make check` (gofmt, vet, tests).
- Windows: `.\build.ps1`, `.\build.ps1 test`, `.\build.ps1 check`.
- Run `check` before every push. CI runs it on Linux (with `-race`) and Windows.
- Run locally: `bin/boredroom init --data ./data`, then
  `BOREDROOM_ENV=dev bin/boredroom serve --data ./data` (http://127.0.0.1:8080).
  `./data` is gitignored and disposable.

## Environments

- Dev instances (`BOREDROOM_ENV=dev`) hold throwaway data: reset or rebuild them freely.
- The prod instance (`BOREDROOM_ENV=prod`) holds real history. Never test against it.
- Schema changes are forward-only migrations; the store takes a `VACUUM INTO`
  backup before migrating. A rollback means restoring that backup, so test
  migrations on a copy of real data first.

## Rules for this repo (it is public)

- No personal content: no names, emails, hostnames, IPs, network details,
  keys, interest profiles, private notes or other project names. Examples and
  comments use neutral topics.
- The engine ships with no content and must run with zero packs. The only
  pack in the repo is `examples/packs/demo`, which the tests use.
- Private material (content packs, the tools that build them, seed settings,
  roadmap, handoff notes) lives outside the repo. If a sibling folder
  `../boredroom-notes` exists, read its `handoff.md` and `roadmap.md` before
  larger changes.
- Read the full diff before every push. Work goes straight to `main` with
  small commits; no force-push.

## Code conventions

- Everything the user does is an event in the append-only ledger
  (`core/ledger`, no UPDATE or DELETE). Derived state lives in projections
  that `boredroom rebuild` recomputes from events. New state needs an event
  type and a projection, not a mutable table.
- Old events must stay readable forever. To change a payload, add a version to
  `EventVersions` (`core/engine/doctor.go`), keep reading the old one, and add
  a new fixture under `core/engine/testdata/history`. Never edit an existing one.
  Put stricter authoring checks in `Validate`, which replay doesn't call.
- Content (kinds, concepts, notes) arrives at runtime through the page, the API
  (`PUT /api/v1/catalog/{source}`) or a pack import, and is stored as events.
- Keep `gofmt` clean. Line endings are LF (`.gitattributes`); `.ps1` files are CRLF.
- Match the style of the code around a change.
