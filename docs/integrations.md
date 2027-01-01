# Integrations

Everything here is optional, and none of these tools is needed. Two contracts are open to others:

- **In:** the [REST API](api.md), for programs that give work to the cluster.
- **Out:** the [OpenAI-compatible interface](ai-runtimes.md), for models and gateways that the agents use.

The table tells how each tool fits and what has been tried together.

| Tool | How it fits | State |
|---|---|---|
| [ai-workflow-toolkit](https://github.com/JSP-IT/ai-workflow-toolkit) | A step submits a job with an `Idempotency-Key` from its own run, waits, and reads the results. Token: `operator` | Works on both sides since version 0.2.0 of both. A list becomes one job with many items. Tried together with the mock model |
| [rag-quality-studio](https://github.com/JSP-IT/rag-quality-studio) | `rag.prepare` makes the chunks and vectors for your own search service, which the studio then evaluates. The studio does not talk to this framework itself | Through files |
| [handlet-computer](https://github.com/JSP-IT/handlet-computer) | Its `battery_monitor.py` gives the battery's state to the agent through a file | The reader is tested with the format of the tool; [not on a device](raspberry-pi.md#handlet) |
| [mcp-capability-registry](https://github.com/JSP-IT/mcp-capability-registry) | It compares descriptions of MCP servers. This framework is not an MCP server, so there is nothing for it to read yet | Below |
| ConfidentialPath, or another gateway with an OpenAI-compatible interface | An agent uses it as a provider of the type `openai`; the gateway applies its own rules before a model sees anything | The provider type is ready; not tested with it |
| Prometheus | `GET /metrics` with a `viewer` token | Ready |
| Other orchestrators (Airflow, Temporal, n8n…) | The REST API, as below | Ready |

## Together with other applications

Some applications under one parent domain, such as `daf.example.com` and `rag.example.com`, can share the language and the
appearance. A common start page makes the cookie `workbench_preferences` for the parent domain, with a value such as
`language=fi&theme=dark&domain=example.com`. Then:

- the console uses these when it opens and when you return to its window, before its own earlier choice, and saves the
  language for the signed-in person too;
- a change in the console goes to the cookie, and so to the other applications.

The console never makes the cookie, and ignores one whose `domain` is not its own address or a parent of it. Without it
everything works as before. The cookie has nothing secret, and it has no effect on who may do what.

The start page can also show a few numbers of this application, such as how many nodes are ready, when `SUMMARY_ORIGIN` has
its address: see [the summary](api.md#a-summary-for-a-common-start-page).

## A pattern for orchestrators

1. Make an `operator` token with the lowest classification that is enough.
2. Submit with an `Idempotency-Key` that comes from your own run and step. If the answer gets lost, send the same again.
3. Ask for `GET /api/v1/jobs/{id}` until `status` is `succeeded`, `partial`, `failed` or `cancelled`. Every 2–5 seconds is
   enough. Set your own time limit and `POST …/cancel` when it is reached.
4. Read `…/results?format=jsonl`, and handle failed items one by one.
5. Keep the job's id. `DELETE /api/v1/jobs/{id}` removes its data when you no longer need it.

```mermaid
sequenceDiagram
  participant W as Your workflow
  participant C as Controller
  W->>C: POST /jobs, Idempotency-Key
  C-->>W: 201 id (200 for the same key)
  loop every few seconds
    W->>C: GET /jobs/{id}
    C-->>W: status, counts
  end
  W->>C: GET /jobs/{id}/results?format=jsonl
```

## MCP

An application that speaks the Model Context Protocol can use the cluster through a small MCP server in front of the REST
API. This project does not have one. If you make one, these tools fit the API as it is:

| Tool | Operation | Notes |
|---|---|---|
| `list_workloads` | `GET /workloads` | The schemas are JSON Schema already |
| `submit_job` | `POST /jobs` | Ask the user first: it uses other people's computers |
| `job_status`, `job_results` | `GET /jobs/{id}`, `…/results` | |
| `cancel_job` | `POST /jobs/{id}/cancel` | |

Leave the operations on nodes, users and enrollment out: a model should not have them.
