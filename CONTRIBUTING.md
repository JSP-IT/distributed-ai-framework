# Contributing

Thank you for helping. Bug reports, reports from real devices, translations, documentation and code are all welcome.

- Search the existing issues first. For a bug tell what you did, what you expected and what happened, the version, and
  the output of `daf-agent check` if it concerns a node. Remove real documents, names, tokens and addresses.
- Security problems go through [private reporting](SECURITY.md), not public issues.
- Talk about large changes in an issue before writing them.

## Things that do not change

1. The owner's limits win over the controller, always, and the agent checks them itself.
2. Agents run only handlers that are compiled into them. No shell, no downloaded code, no search for computers, no
   installation from a distance.
3. No claim without a test or a measurement: what has not been tried on a device is called not tested, and several
   computers are never presented as one graphics processor.
4. The demo and the tests need no paid service and no graphics processor, and mock results are marked as mock.

## Development

You need Go 1.27, Node.js 26 and Docker (for PostgreSQL 18 and the demo).

```bash
docker run -d --name daf-testpg -e POSTGRES_PASSWORD=test -p 127.0.0.1:8529:5432 postgres:18-alpine
export DAF_TEST_POSTGRES=postgres://postgres:test@127.0.0.1:8529/postgres

go vet ./... && go test -race ./...               # the integration tests start real agents
go run golang.org/x/vuln/cmd/govulncheck@v1.10.0 ./...
go run ./scripts/licenses

cd dashboard
npm ci
npm run contract                                  # fails when src/schema.ts is behind api/openapi.json
npm run lint && npm run typecheck && npm test && npm run build && npm run licenses && npm audit
npm run e2e                                       # the console in Google Chrome, with three workers in Docker
npm run e2e:keycloak                              # single sign-on with a real Keycloak; needs 1 GB of memory
npm run screenshots                               # after visible changes; look at every picture
npm run dev                                       # the console alone, against a controller on port 8520
```

Without `DAF_TEST_POSTGRES` the integration tests in `tests/` are skipped. The ports of this project are 8520–8529.

### Contracts first

- **REST:** change `api/openapi.json`, then the code, then `npm run generate` in `dashboard/`. The tests compare every
  answer with the contract and try every operation with every role.
- **Agents:** change `api/proto/daf/node/v1/node.proto` and run `scripts/generate.sh` (protoc 37, protoc-gen-go v1.36.12,
  protoc-gen-go-grpc v1.6.2). Never reuse a field number; old agents must keep working within a major version.
- **Database:** add a new file to `controller/internal/store/migrations`; never change a released one.

### A new handler

1. A definition in `workloads/definitions` with the schemas of the input, the parameters and the result, and an example.
2. The code in `workloads/handlers`. It gets data and a `Runtime` for models, and gives data back. It must be safe to run
   twice, must not use files or the network, and must treat the document as data, not as instructions.
3. Tests with the mock model, its rule in `adapters/mock.go`, and a row in `docs/jobs.md`.

### Texts

The console has all texts in `dashboard/src/i18n/en.ts` and `fi.ts`; the tests check that both have the same keys.
Documentation is in English. Use plain words and short sentences.

## Pull requests

One subject at a time, with tests, and an entry under *Unreleased* in the changelog when users notice the change. CI must
pass. Contributions are licensed under Apache-2.0.

## Releases

A maintainer updates `VERSION`, `dashboard/package.json`, the version in `api/openapi.json`, `CHANGELOG.md` and
`.github/release-notes-v<version>.md`, merges them, and pushes the tag `v<version>`. The *Release* workflow builds the
archives, the checksums and the container images.
