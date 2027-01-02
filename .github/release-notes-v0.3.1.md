A small release: a computer that has been off for a long time now tells how it gets back to the cluster.

## What is new

- **When the certificate of a computer has expired**, because the computer was off for over 30 days, the agent's log and `daf-agent status` tell it and how to join again. Before, the agent only failed to connect. The [guide](https://github.com/JSP-IT/distributed-ai-framework/blob/v0.3.1/docs/installation.md#a-computer-that-was-off-for-over-30-days) has the same steps.
- **Fixed:** a computer that was approved at the very moment when it asked to join could leave its notification *is waiting for approval* open.
- The pictures of the documents show the console as it is now.

All changes are in the [changelog](https://github.com/JSP-IT/distributed-ai-framework/blob/v0.3.1/CHANGELOG.md).

## Updating

Make a backup first, as before every update. From 0.2.0 or later the database does not change. From 0.1.0 it does, and the older version does not open it after that. Update the controller before the agents. The message about an expired certificate needs the new agent.

## Know this first

- Used as a whole on Linux x64 only. On Linux ARM64, macOS and Windows the tests of the agent run on GitHub's computers, but the maintainers have not used the programs there or on a Raspberry Pi. Reports are welcome.
- Ollama has been tried with real models on one Linux computer without a graphics processor. llama.cpp and the other runtimes have been tested with simulated servers only.
- Single sign-on has been tried with Keycloak 26. Other providers have not been tried.
- Computers work side by side on separate tasks. Their memory and graphics processors do not add up.
- One controller at a time. See the known limits in [SECURITY.md](https://github.com/JSP-IT/distributed-ai-framework/blob/v0.3.1/SECURITY.md).

## Getting started

- Try it: clone the repository and run `deployment/demo/demo.sh` (Docker, about 2 GB of memory, no graphics processor).
- Use it: [installation](https://github.com/JSP-IT/distributed-ai-framework/blob/v0.3.1/docs/installation.md) of the controller and the agents.

## Assets

- `distributed-ai-framework_0.3.1_<system>_<arch>`: the controller with the console, the agent, `dafctl`, service files, examples, documentation and licences.
- `SHA256SUMS`: checksums of the archives.
- Container images `ghcr.io/jsp-it/distributed-ai-framework-controller:0.3.1` and `ghcr.io/jsp-it/distributed-ai-framework-agent:0.3.1` for `linux/amd64` and `linux/arm64`.
