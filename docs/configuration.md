# Configuration

## Controller

Environment variables. Those marked *secret* can also come from a file: `DAF_SECRET_KEY_FILE=/run/secrets/key`.

| Variable | Default | |
|---|---|---|
| `DAF_DATABASE_URL` | | *Secret, required.* `postgres://user:password@host:5432/daf`, PostgreSQL 18 or newer |
| `DAF_SECRET_KEY` | | *Secret, required.* 32 random bytes in base64: `openssl rand -base64 32`. Encrypts the authority's key and the signing key |
| `DAF_ADMIN_EMAIL`, `DAF_ADMIN_PASSWORD` | | Makes the first administrator when there are no users. The password is a *secret* with at least 12 characters |
| `DAF_HTTP_ADDR` | `127.0.0.1:8520` | Console and REST API |
| `DAF_PUBLIC_URL` | `http://localhost:8520` | The console's address for people. With https the session cookie is `Secure` |
| `DAF_TRUST_PROXY` | `false` | `true` when there is **exactly one** reverse proxy in front of the console: the last address of `X-Forwarded-For` is then the client's, for the audit log and for stopping guesses. The proxy must add that header, and port 8520 must be reachable only through it; otherwise anyone can make up an address |
| `DAF_HTTP_TLS_CERT`, `DAF_HTTP_TLS_KEY` | | Files, if the controller serves HTTPS itself |
| `DAF_GRPC_ADDR` | `:8521` | For the agents, mutual TLS |
| `DAF_GRPC_NAMES` | `localhost,127.0.0.1` | Names and addresses that agents use; they go into the controller's certificate |
| `DAF_HEARTBEAT_SECONDS` | `5` | How often agents report (1–60) |
| `DAF_LEASE_SECONDS` | `30` | How long a silent node keeps its tasks (at least two heartbeats) |
| `DAF_NODE_CERT_DAYS` | `30` | Life of a node's certificate (1–365). A node that is off for longer must [join again](installation.md#a-computer-that-was-off-for-over-30-days) |
| `DAF_HISTORY_DAYS` | `90` | Finished jobs are deleted after this; `0` keeps them |
| `DAF_METRICS_DAYS` | `14` | Measurements of the nodes |

Single sign-on. These names are the same in other applications, so they do not begin with `DAF_`:

| Variable | Default | |
|---|---|---|
| `OIDC_ISSUER` | | Turns [single sign-on](single-sign-on.md) on. The issuer's address exactly as the provider gives it, such as `https://auth.example.com/realms/example`. It must be https, or a `localhost` or `*.localhost` address |
| `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET` | | Needed with the issuer. The second one is a *secret* |
| `OIDC_PROVIDER_NAME` | | Name on the sign-in button |
| `AUTH_LOCAL_LOGIN` | `true` | `false` leaves only single sign-on. Without an issuer it has no effect |
| `OIDC_ALLOW_HTTP` | `false` | `true` accepts an issuer with http in a network that you trust. Passwords then travel without encryption |

A common start page. This name is the same in other applications too:

| Variable | Default | |
|---|---|---|
| `SUMMARY_ORIGIN` | | The one address, such as `https://workbench.example.com`, whose pages may read [the summary](api.md#a-summary-for-a-common-start-page) in the browser of a signed-in person. Write it as browsers do: scheme and name in small letters, a port only if it is not the usual one, no path and no slash at the end. Anything else stops the start with a message. Empty: no other address |

A shorter lease recovers sooner and is more easily fooled by a bad connection.

## Agent

`agent.yaml` belongs to the owner of the computer. `daf-agent init` writes one with explanations.

| System | File | Data folder |
|---|---|---|
| Linux | `/etc/daf-agent/agent.yaml` | `/var/lib/daf-agent` |
| Windows | `C:\ProgramData\daf-agent\agent.yaml` | `C:\ProgramData\daf-agent\data` |
| macOS | `/usr/local/etc/daf-agent/agent.yaml` | `/usr/local/var/daf-agent` |

`--config` or `DAF_AGENT_CONFIG` points to another file. `DAF_CONTROLLER`, `DAF_NODE_NAME` and `DAF_DATA_DIR` replace
values of the file, for containers. `daf-agent run` takes the token of a new node from `DAF_ENROLL_TOKEN`, or from the file
that `DAF_ENROLL_TOKEN_FILE` names; it waits for the file, and the file wins if both are set. A misspelled setting is an error, never ignored.

| Setting | Default | |
|---|---|---|
| `controller` | | *Required.* `host:8521` |
| `serverName` | | The name in the controller's certificate, when the address is another |
| `name` | the computer's name | The name in the console: letters, numbers, spaces, dots and lines, at most 63. Other characters of the computer's own name become lines |
| `mode` | `standard` | `lightweight`: one task at a time. `monitor`: reports only, takes no tasks |
| `consent.accepted`, `consent.by` | `false` | Without the owner's consent and name the agent does nothing |
| `labels` | | Jobs can ask for them, for example `site: office` |
| `limits` | below | |
| `requireNetworkIsolation` | `false` | Take no tasks unless they can be cut off from the network |
| `batteryFile` | | A JSON file with `percent` and `status`, for batteries that the system does not see |
| `providers` | | [AI runtimes](ai-runtimes.md) |

### Limits

An administrator can set the same limits for the node in the console. For each one the **stricter** value counts, so the
controller can never loosen what the owner has set. The agent checks them itself before every task.

| Limit | Default | |
|---|---|---|
| `maxCpuPercent` | `80` | No new tasks while the whole computer uses more |
| `maxMemoryMb` | half of the memory | For all task processes together. A task that uses more than its share is ended |
| `maxConcurrentTasks` | half of the processors, 1–4 | |
| `allowGpu` | `false` | Whether the runtime may use the graphics processor. Enforced with Ollama; others decide when they start |
| `idleOnly`, `idleMinutes` | `false`, `10` | Only when nobody has used the computer for this long |
| `schedule` | always | Days and hours in the computer's local time; may cross midnight |
| `allowOnBattery`, `minBatteryPercent` | `false`, `30` | |
| `maxTemperatureC` | `85` | `0`: no limit |
| `maxNetworkMbPerDay` | `0` (no limit) | Traffic of the agent: tasks, results and providers outside this computer |
| `allowedCategories` | all | `language`, `documents`, `embeddings`, `combine` |
| `maxClassification` | `internal` | `public`, `internal`, `confidential`, `restricted` |

Limits stop **new** tasks. Running ones finish, except when the owner uses `stop-tasks` or an administrator the emergency
stop. A temperature, a battery or an idle time that cannot be measured is shown as unknown in the console; an unknown idle
time, and a `batteryFile` without a fresh reading, stop new tasks.

The limits concern the agent and its task processes. An AI runtime such as Ollama is a program of its own with its own
memory and processor use; limit it with its own settings or the operating system.
