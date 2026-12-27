# Architecture

```mermaid
flowchart LR
  person([People]) -->|browser| console[Console<br>React]
  program([Programs]) -->|REST, OpenAPI| api
  subgraph controller[Controller]
    console --> api[REST API<br>events, metrics]
    api --> core[Core<br>jobs, nodes, access]
    core --> scheduler[Scheduler]
    rpc[gRPC server] --> core
    ca[Authority<br>certificates, signing] --> rpc
  end
  core --> db[(PostgreSQL)]
  subgraph a[Computer A]
    agent1[Agent] --> task1[Task process]
    agent1 --> ollama[Ollama]
  end
  subgraph b[Computer B]
    agent2[Agent] --> task2[Task process]
    agent2 --> llama[llama-server]
  end
  agent1 ==>|mutual TLS| rpc
  agent2 ==>|mutual TLS| rpc
```

The agents open the connections. A computer that takes part needs no open ports, and the controller never connects to it.

## Parts

| Part | Folder | Task |
|---|---|---|
| Controller | `controller/` | One program: REST API, console, gRPC for agents, job queue, node registry, certificates |
| Scheduler | `scheduler/` | Decides which node gets which task. A pure function without clock, database or network |
| Node agent | `agent/` | Enrolls, measures, enforces the owner's limits, runs tasks in processes of their own |
| Resource manager | `agent/internal/limits` | Combines the owner's limits with the controller's; the stricter one always wins |
| Capability registry | `controller/internal/core`, `agent/internal/sysinfo` | What each node has: processor, memory, graphics, runtimes, models, handlers |
| Workloads | `workloads/` | Signed definitions (data) and handlers (compiled code) |
| Adapters | `adapters/` | One interface for all AI runtimes |
| Console | `dashboard/` | React and TypeScript; built into the controller |
| Contracts | `api/` | `openapi.json` for programs, `proto/` for agents |
| Client | `client/` | Go library and `dafctl` |
| Mode C | `experimental/modelsharding` | An interface only; nothing uses it |

The controller and the agent know each other only through `api/proto`. Handlers know models only through the adapter
interface and never see an address or a key.

## A computer joins

```mermaid
sequenceDiagram
  actor Owner
  actor Admin
  participant Agent
  participant Controller
  Admin->>Controller: make a one-time token
  Admin-->>Owner: token, by a safe way
  Owner->>Agent: limits and consent in agent.yaml, token
  Agent->>Agent: make a key (it never leaves the computer)
  Agent->>Controller: token, certificate request, capabilities
  Note over Agent,Controller: The token has the fingerprint of the controller's authority,<br>so a false controller is noticed
  Owner-->>Admin: the key's fingerprint that the agent shows
  Admin->>Controller: compare and approve
  Controller-->>Agent: certificate, public key for workloads
  Agent->>Controller: session with mutual TLS
```

Certificates last 30 days by default. The agent renews its own after two thirds of that time with a new key, and the old
one stops working when the new one is used first. Revoking a node ends its session at once.

## A task runs

```mermaid
sequenceDiagram
  participant Queue as PostgreSQL
  participant Controller
  participant Agent
  participant Task as Task process
  participant Model as AI runtime
  Controller->>Queue: lock the task, make a lease
  Controller->>Agent: signed definition, input, parameters
  Agent->>Agent: check the signature, the handler and the owner's limits
  Agent->>Task: start with its own limits
  Task->>Agent: ask for a model
  Agent->>Model: only a provider that may see this data
  Model-->>Task: answer, through the agent
  Task-->>Agent: result
  Agent->>Controller: result (sent again until it is accepted)
  Controller->>Queue: check the schema, store once
  loop every few seconds
    Agent->>Controller: heartbeat: running tasks, measurements
    Controller->>Queue: extend the leases
  end
```

- The dispatcher looks at the queue when something changes, and every second. The most urgent task goes first; a waiting
  task rises by one priority level in five minutes, so nothing waits for ever behind urgent work.
- Among the nodes that can take a task, the score prefers free slots, an idle processor, spare memory, a short way to the
  controller and no recent failures. Work without a model avoids nodes with a graphics processor.
- For every waiting task the console tells how many nodes refused it for which reason.

## When something fails

| What happens | What the framework does |
|---|---|
| A node disappears | No heartbeat: when the lease ends (30 seconds by default) its tasks return to the queue and go to other nodes |
| It returns with a finished result | The result is accepted if the task still waits; otherwise it is answered as old and changes nothing |
| The agent is stopped in order | It gives its tasks back at once |
| The agent starts again | Its first heartbeat tells that it has no tasks, and the old ones are freed |
| The controller starts again | Leases get one more period, agents reconnect, and nothing starts twice |
| The same result comes twice | The second one is recognized as a duplicate |
| A task fails | It is tried again after 2, 4, 8… seconds, first on another node, at most `maxAttempts` times (3 by default) |
| A task takes nodes down with it | After five lost nodes the task fails, so that it cannot go round for ever |
| A task takes too long | The agent ends its process; the controller does the same for a node that does not answer |
| Two controllers use one database | The second one refuses to start |

Work that is lost with a node is counted apart from failures, so a switched-off computer does not use up the attempts.
Results wait in the memory of the agent: if it is restarted before it could send one, the task is done again. Tasks must
therefore be safe to run twice, and all built-in ones are.

## Limits

One controller works at a time; there is no hot standby. Keep PostgreSQL backed up: it has everything except
`DAF_SECRET_KEY`. The scheduler looks at no more than the 500 most urgent tasks at a time. A job can have 10 000 items and 50 000
tasks, an input 8 MB, a result 12 MB and a request 64 MB.
