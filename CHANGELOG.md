# Changelog

All notable changes to this project are documented in this file. The format is based on
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.3.1] - 2027-01-02

### Added

- When the certificate of a node has expired, because the computer was off for over 30 days, the agent's log and `daf-agent status` tell
  it and how to join again. The guide has the same steps.

### Fixed

- A computer that was approved at the very moment when it asked to join could leave its notification *is waiting for approval* open.

## [0.3.0] - 2027-01-01

### Added

- `GET /api/v1/summary`: a few numbers for a common start page of several applications, and the days when API tokens end
  ([docs/api.md](docs/api.md#a-summary-for-a-common-start-page)). With the new setting `SUMMARY_ORIGIN` the pages of one
  other address can read it, and nothing else, with the person's own session. Off by default.
- The list of jobs keeps the chosen status in its address, so that other pages can link to the open or the failed jobs.

### Changed

- The documents tell that Ollama has been tried with real models, and what has not.
- `dafctl bench` compares your own computers and models ([benchmarks/README.md](benchmarks/README.md)): one or more models
  with `--model`, fixed sets of prompts in English and Finnish with short and long answers, a warm-up that is not in the
  results, and output tokens per second from end to end. It measures also a cluster of one computer, and named computers
  alone with `--only`. Failed and repeated tasks are counted and do not end the run. `--json` and `--markdown` write the
  results to a file without the names of the computers, and `dafctl bench compare` compares two files that did the same
  work.
- The benchmark with a model now sends prompts (`inference.batch`) and not texts to summarize, 12 tasks in a round if
  `--items` does not tell, so its numbers are not comparable with the earlier ones. With many models to choose from, it asks
  for `--model`.

## [0.2.0] - 2026-12-27

### Added

- **Single sign-on** with Keycloak or another OpenID Connect provider
  ([docs/single-sign-on.md](docs/single-sign-on.md)): roles from the provider, sign-out in both directions, and
  optionally no passwords here at all. Off by default.
- **Role `auditor`**, for people and API tokens: reads what a viewer does, and also the audit log, the users and the API
  tokens without their secrets. It changes nothing. The first start updates the database; version 0.1.0 does not open it
  after that, so make a backup first.
- **Shared language and appearance:** when a common start page has made the cookie `workbench_preferences`, the console
  follows it and updates it. Alone nothing changes.
- `DAF_TRUST_PROXY=true` for a controller behind one reverse proxy: the audit log and the counter of wrong passwords use
  the client's address and not the proxy's.
- `daf-agent run` accepts `DAF_ENROLL_TOKEN_FILE` and waits until the file is there, for installations in which the token is
  made after the agent has started.

### Changed

- `POST /api/v1/auth/logout` answers 200 with a `location` for a session that came from single sign-on; the browser goes
  there to end it at the provider too. For other sessions it is 204 as before. A user has the new field `singleSignOn`.
- An open page notices at once when its session ends, for example because an administrator has changed the role.
- In the audit log, the name and the classification of a job whose data the reader may not see are left out. This concerns
  also an `admin` token whose highest classification is below the job's.
- The Finnish names of the roles are now Lukija, Auditoija, Käyttäjä and Ylläpitäjä.

### Fixed

- A saved dark or light appearance is in use before the page is drawn for the first time.
- The role of a user is readable in full also on a narrow screen, and so is the hint of the filter of the audit log.

## [0.1.0] - 2026-12-27

First version: distributed tasks over the computers that you already have.

### Added

- **Controller** with a durable job queue in PostgreSQL: priorities, leases, limited retries, time limits, cancellation,
  idempotent submitting and results, and recovery of the work of lost nodes.
- **Node agent** for Linux (x64, ARM64), macOS (Intel, Apple silicon) and Windows x64: the owner's consent and limits,
  pause and emergency stop on the computer itself, tasks in processes of their own.
- **Enrollment** with a one-time token, a key that stays on the node and an administrator's approval; mutual TLS with
  renewal and revocation.
- **Scheduler** that follows capabilities, models, memory, graphics, labels, data classification and load, and explains
  why a task waits.
- **Ten workloads:** summaries, translation, classification, information extraction, structured output, batch prompts,
  embeddings, preparation for retrieval, document processing and combining of results. Definitions are signed.
- **Pipelines** in which specialized workers use each other's results.
- **AI runtimes:** Ollama, llama.cpp, OpenAI-compatible servers, an example adapter for models in Python, and a mock.
- **Console** in English and Finnish, light and dark, also on a phone; REST API with an OpenAPI contract; `dafctl`; a Go
  client; metrics for Prometheus.
- **Roles, API tokens, data classification and an audit log.**
- **Demo** with three workers in Docker, a benchmark, and examples for systemd, launchd, Windows, Raspberry Pi and
  Handlet.
- **Experimental interface** for dividing one model between computers, without an implementation.

### Fixed

Found after the code was published and before the first release:

- A quick task could go over its memory limit between two measurements and still succeed. The peak now counts.
- The agent did not start with its default name when the computer's name was too long or had other characters.
- The agent's log and its messages about mistakes in the configuration file no longer repeat values from the file, such as
  an API key in a wrong place.
- Strange numbers from `nvidia-smi` and other sources of measurements are unknown or bounded, not wrapped around.

[Unreleased]: https://github.com/JSP-IT/distributed-ai-framework/compare/v0.3.1...HEAD
[0.3.1]: https://github.com/JSP-IT/distributed-ai-framework/compare/v0.3.0...v0.3.1
[0.3.0]: https://github.com/JSP-IT/distributed-ai-framework/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/JSP-IT/distributed-ai-framework/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/JSP-IT/distributed-ai-framework/releases/tag/v0.1.0
