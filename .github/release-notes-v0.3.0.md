You can now measure how fast your own computers and models answer, and compare them.

## What is new

- **`dafctl bench`** sends the same prompts to one or several models on one or several of your computers, and tells the speed and the failures of each. The result can be saved as a file without names of computers and compared with a later one. It measures speed, not how good the answers are, and no electricity. [How it works](https://github.com/JSP-IT/distributed-ai-framework/blob/v0.3.0/benchmarks/README.md).
- **Figures for a common start page**, such as that of [AI Security Workbench](https://github.com/JSP-IT/ai-security-workbench): computers online, open and failed jobs. Off until `SUMMARY_ORIGIN` is set.
- The list of jobs keeps the chosen status in its address, so a link can open the failed ones.

All changes are in the [changelog](https://github.com/JSP-IT/distributed-ai-framework/blob/v0.3.0/CHANGELOG.md).

## Updating

Make a backup first, as before every update. From 0.2.0 the database does not change. From 0.1.0 it does, and the older version does not open it after that. Update the controller before the agents.

## Know this first

- Used as a whole on Linux x64 only. On Linux ARM64, macOS and Windows the tests of the agent run on GitHub's computers, but the maintainers have not used the programs there or on a Raspberry Pi. Reports are welcome.
- Ollama has been tried with real models on one Linux computer without a graphics processor. llama.cpp and the other runtimes have been tested with simulated servers only.
- Single sign-on has been tried with Keycloak 26. Other providers have not been tried.
- Computers work side by side on separate tasks. Their memory and graphics processors do not add up.
- One controller at a time. See the known limits in [SECURITY.md](https://github.com/JSP-IT/distributed-ai-framework/blob/v0.3.0/SECURITY.md).

## Getting started

- Try it: clone the repository and run `deployment/demo/demo.sh` (Docker, about 2 GB of memory, no graphics processor).
- Use it: [installation](https://github.com/JSP-IT/distributed-ai-framework/blob/v0.3.0/docs/installation.md) of the controller and the agents.

## Assets

- `distributed-ai-framework_0.3.0_<system>_<arch>`: the controller with the console, the agent, `dafctl`, service files, examples, documentation and licences.
- `SHA256SUMS`: checksums of the archives.
- Container images `ghcr.io/jsp-it/distributed-ai-framework-controller:0.3.0` and `ghcr.io/jsp-it/distributed-ai-framework-agent:0.3.0` for `linux/amd64` and `linux/arm64`.
