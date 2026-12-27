First release of the Distributed AI Framework: use the computers that you already have as one coordinated group of AI workers. A controller keeps a durable queue of jobs, and an agent on each computer runs the tasks that the computer can and may do, with a local model. When a computer disappears in the middle, the others finish its work.

## Highlights

- **Distributed batches:** summaries, translation, classification, information extraction, structured output, embeddings, document processing and preparation for retrieval (RAG).
- **Pipelines** of specialized workers that use each other's results and end in one report.
- **Recovery:** leases, limited retries and idempotent results; a lost computer or a restarted controller does not lose work.
- **The owner decides:** limits for processor, memory, graphics, hours, battery, heat, network and data classification on the computer itself, and an emergency stop that works without a connection.
- **Careful by design:** mutual TLS, a one-time token plus approval for each computer, signed workload definitions, tasks in processes of their own, roles and an audit log. No shell and no remote code.
- **Runtimes:** Ollama, llama.cpp and any OpenAI-compatible server.
- **Console** in English and Finnish, light and dark; REST API with an OpenAPI contract; the command line tool `dafctl`.

## Know this first

- Used as a whole on Linux x64 only. On Linux ARM64, macOS and Windows the tests of the agent run on GitHub's computers, but the maintainers have not used the programs there or on a Raspberry Pi. Reports are welcome.
- Ollama, llama.cpp and the other runtimes have been tested with simulated servers, not with real models.
- Computers work side by side on separate tasks. Their memory and graphics processors do not add up. Dividing one model between computers is only an experimental interface without an implementation.
- One controller at a time; no single sign-on yet. See the known limits in [SECURITY.md](https://github.com/JSP-IT/distributed-ai-framework/blob/v0.1.0/SECURITY.md).

## Getting started

- Try it: clone the repository and run `deployment/demo/demo.sh` (Docker, about 2 GB of memory, no graphics processor).
- Use it: [installation](https://github.com/JSP-IT/distributed-ai-framework/blob/v0.1.0/docs/installation.md) of the controller and the agents.

## Assets

- `distributed-ai-framework_0.1.0_<system>_<arch>`: the controller with the console, the agent, `dafctl`, service files, examples, documentation and licences.
- `SHA256SUMS`: checksums of the archives.
- Container images `ghcr.io/jsp-it/distributed-ai-framework-controller:0.1.0` and `ghcr.io/jsp-it/distributed-ai-framework-agent:0.1.0` for `linux/amd64` and `linux/arm64`.
