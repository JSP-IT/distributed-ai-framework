# Distributed AI Framework

[![CI](https://github.com/JSP-IT/distributed-ai-framework/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/JSP-IT/distributed-ai-framework/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/JSP-IT/distributed-ai-framework)](https://github.com/JSP-IT/distributed-ai-framework/releases)
[![License: Apache-2.0](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
![Go 1.27](https://img.shields.io/badge/Go-1.27-00add8)
![React 19](https://img.shields.io/badge/React-19-149eca)
![TypeScript](https://img.shields.io/badge/TypeScript-6-3178c6)
![PostgreSQL 18](https://img.shields.io/badge/PostgreSQL-18-4169e1)
![gRPC](https://img.shields.io/badge/gRPC-mTLS-244c5a)

Use the computers that you already have as one coordinated group of AI workers. A **controller** keeps a durable queue of
jobs. A small **agent**, installed by the owner of each computer, takes tasks that the computer can and may do, runs them
with a **local model** (Ollama, llama.cpp or any OpenAI-compatible server) and sends the results back. When a computer
disappears in the middle, the others finish its work.

The console is in English and Finnish (*Hajautettu tekoäly*), in light and dark.

![The overview: three computers, their resources, the running jobs and the history of the day](docs/screenshots/overview.png)

## What it does

- **Distributes independent work.** Summaries, classification, translation, information extraction, embeddings, document
  processing, preparation for retrieval (RAG), structured output and batch prompts, over as many computers as you have.
- **Combines specialized workers.** A pipeline sends each document through stages, each on the computer that suits it, and
  joins the results into one report.
- **Survives trouble.** Jobs, leases and results are in PostgreSQL. A lost computer, a restarted agent or a restarted
  controller does not lose work, and the same result is never counted twice.
- **Lets owners decide.** Processor, memory, graphics, hours, battery, heat, network, data classification: the limits on
  the computer itself always win. The owner can pause or stop everything there, also without a connection.
- **Trusts carefully.** Mutual TLS, a one-time token plus an administrator's approval for each computer, signed workload
  definitions, roles, optional single sign-on and an audit log.
- **Shows what happens.** Live state, network map, queue with the reason why each task waits, history and performance.

### What it is not

- **Not one big graphics processor.** Computers work side by side on separate tasks. Their memory and graphics processors
  do not add up, and a model must fit in one of them. Dividing one model between computers is an
  [experimental interface](docs/mode-c.md) without an implementation.
- **Not remote control.** There is no shell, no search for computers on the network and no installation from a distance.
  Agents run only the handlers that are compiled into them.

## Try it on one computer

You need Docker with Compose and about 2 GB of free memory. No graphics processor, account or paid service.

```bash
git clone https://github.com/JSP-IT/distributed-ai-framework.git
cd distributed-ai-framework
deployment/demo/demo.sh          # controller, database and three workers
```

The script goes through the whole story: it starts the controller, enrolls three workers, shows their resources, submits
a batch, **kills a worker in the middle**, waits for the others to finish its work, prints the results and the history.
The console stays at <http://localhost:8520>; the script prints the password.

The demo uses a **mock model** that follows simple rules. It is there to show the framework, it is not artificial
intelligence, and the console marks its results. Remove everything with `deployment/demo/demo.sh down`.

## Use it for real

1. Start the controller: copy `.env.example` to `.env`, fill it in and run `docker compose up -d`.
2. Make an enrollment token in the console and install the agent on each computer:
   [Linux, Windows, macOS](docs/installation.md), [Raspberry Pi and Handlet](docs/raspberry-pi.md).
3. Compare the key's fingerprint, approve the computer, and submit a job from the console, with `dafctl` or through the
   [REST API](docs/api.md).

```bash
export DAF_URL=https://ai.example.com DAF_TOKEN=daf_…
dafctl submit --wait examples/jobs/multi-agent.json
```

| Pipeline of specialized workers | On a phone |
|---|---|
| ![A finished pipeline: extract, classify, summarize and combine](docs/screenshots/pipeline.png) | <img src="docs/screenshots/phone-overview.png" alt="The overview on a phone" width="260"> |

The pictures show example data. More of them: [English](docs/screenshots/) and [Finnish](docs/screenshots/fi/).

## What works where

| Part | State |
|---|---|
| Distributed tasks (mode A) | Complete |
| Pipelines of specialized workers (mode B) | Complete for the built-in workloads |
| One model on several computers (mode C) | Interface and calculation only, experimental, not connected to anything |
| Controller and agent on Linux x64 | Built and tested |
| Linux ARM64, macOS, Windows, Raspberry Pi | Built, **not yet tested on real devices** ([matrix](docs/hardware.md)) |
| Ollama | Tried with real models on one Linux x64 computer without a graphics processor: `gemma3:4b` for texts and `embeddinggemma` for embeddings ([details](docs/hardware.md#ai-runtimes)) |
| llama.cpp, other OpenAI-compatible servers | Tested against their documented interfaces with simulated servers, **not yet with real models** |

Measured with the demo, where all three workers share a single four-core computer. Each may use one core and run two
tasks at a time:

| Batch | One worker | Three workers | |
|---|---|---|---|
| 12 tasks that wait 1.5 s for a simulated model | 9.21 s | 3.14 s | 2.9 times as fast |
| 24 documents of 1 MB, work for the processor | 7.33 s | 3.71 s | 2.0 times as fast |

These numbers show what the framework costs, not how fast a model is. `dafctl bench` measures how fast your own computers
and models answer, and compares them: [how it works, and how these were measured](benchmarks/README.md).

## Documentation

| | |
|---|---|
| [Architecture](docs/architecture.md) | Parts, protocol, what happens when something fails |
| [Installation](docs/installation.md) | Controller and agents: install, update, remove |
| [Raspberry Pi and Handlet](docs/raspberry-pi.md) | Light workers, battery, headless use |
| [Configuration](docs/configuration.md) | All settings of the controller and the agent |
| [Single sign-on](docs/single-sign-on.md) | Keycloak or another OpenID Connect provider |
| [Jobs and pipelines](docs/jobs.md) | Workloads, references between stages, retries |
| [AI runtimes](docs/ai-runtimes.md) | Ollama, llama.cpp, others, your own Python model |
| [REST API](docs/api.md) | For other programs; the contract is [api/openapi.json](api/openapi.json) |
| [Integrations](docs/integrations.md) | How other tools can connect |
| [Hardware](docs/hardware.md) | What is built, tested and not tested |
| [One model on several computers](docs/mode-c.md) | The experimental interface and its requirements |
| [Security](SECURITY.md) | Protections, known limits, reporting |

[Contributing](CONTRIBUTING.md) · [Changelog](CHANGELOG.md)

## License

[Apache-2.0](LICENSE). Made by JSP-IT Solutions.
