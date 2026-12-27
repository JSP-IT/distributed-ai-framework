People can now sign in to the Distributed AI Framework with the accounts that they already have, and an auditor can read everything without changing anything. Alone it works as before.

## What is new

- **Single sign-on** with Keycloak or another OpenID Connect provider: roles from the provider, signing out in both directions, and no passwords here at all if you want so. Off by default.
- **The role `auditor`** for people and API tokens: reads also the audit log, the users and the tokens without their secrets.
- **Behind a reverse proxy** the audit log and the counter of wrong passwords use the client's own address, with `DAF_TRUST_PROXY=true`.
- **Automatic installations:** a new agent can wait for a file that has its enrollment token. An administrator still accepts every computer.
- **Language and appearance** can follow a common start page, such as that of [AI Security Workbench](https://github.com/JSP-IT/ai-security-workbench).
- AI Workflow Toolkit 0.2.0 gives a whole list to the cluster as one job.

All changes are in the [changelog](https://github.com/JSP-IT/distributed-ai-framework/blob/v0.2.0/CHANGELOG.md).

## Updating from 0.1.0

Make a backup first: the first start updates the database, and version 0.1.0 does not open it after that. Update the controller before the agents. Users, tokens, nodes and jobs stay.

A program that signs people out through the API: `POST /api/v1/auth/logout` answers 200 with a `location` when the session came from single sign-on, and 204 as before otherwise.

## Know this first

- Used as a whole on Linux x64 only. On Linux ARM64, macOS and Windows the tests of the agent run on GitHub's computers, but the maintainers have not used the programs there or on a Raspberry Pi. Reports are welcome.
- Ollama, llama.cpp and the other runtimes have been tested with simulated servers, not with real models.
- Single sign-on has been tried with Keycloak 26. Other providers have not been tried.
- Computers work side by side on separate tasks. Their memory and graphics processors do not add up.
- One controller at a time. See the known limits in [SECURITY.md](https://github.com/JSP-IT/distributed-ai-framework/blob/v0.2.0/SECURITY.md).

## Getting started

- Try it: clone the repository and run `deployment/demo/demo.sh` (Docker, about 2 GB of memory, no graphics processor).
- Use it: [installation](https://github.com/JSP-IT/distributed-ai-framework/blob/v0.2.0/docs/installation.md) of the controller and the agents.

## Assets

- `distributed-ai-framework_0.2.0_<system>_<arch>`: the controller with the console, the agent, `dafctl`, service files, examples, documentation and licences.
- `SHA256SUMS`: checksums of the archives.
- Container images `ghcr.io/jsp-it/distributed-ai-framework-controller:0.2.0` and `ghcr.io/jsp-it/distributed-ai-framework-agent:0.2.0` for `linux/amd64` and `linux/arm64`.
