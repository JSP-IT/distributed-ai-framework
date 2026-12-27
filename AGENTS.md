# Instructions for coding agents

Distributed AI Framework: a controller (Go, PostgreSQL), node agents (Go) and a console (React, TypeScript). Read
[docs/architecture.md](docs/architecture.md) first and [CONTRIBUTING.md](CONTRIBUTING.md) for the commands and the steps
of common changes.

## Rules

- The owner's limits always win, and the agent enforces them. Never add a way around them, a shell, remote code,
  discovery of computers or unattended installation.
- `scheduler/` stays a pure function: no clock, database, network or logging.
- Handlers get data and a `Runtime`; never addresses, keys, files or the network.
- Everything a node sends is checked again in the controller. Everything the controller sends is checked again in the
  agent.
- Inputs, results, tokens and keys never go to the log.
- Change the contract first (`api/openapi.json`, `api/proto`), then the code.
- Say plainly what has not been tested. Do not describe several computers as one graphics processor.
- Texts of the console go to both `en.ts` and `fi.ts`. Use plain words.
- Dependencies need a permissive licence and an exact version. Actions in workflows are pinned to a commit.

## Before you say that it is ready

`gofmt -l .`, `go vet ./...` (also with `GOOS=windows` and `GOOS=darwin` for `./agent/... ./client/...`),
`go test -race ./...` with `DAF_TEST_POSTGRES` set, and in `dashboard/` `npm run contract`,
`lint`, `typecheck`, `test` and `build`.
After visible changes also `npm run e2e`, and look at the page. Do not weaken or skip a test to make it pass.
