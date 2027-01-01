# REST API

The contract is [api/openapi.json](../api/openapi.json) (OpenAPI 3.1). A running controller gives the same document at
`/api/v1/openapi.json`. The integration tests check the controller's real answers against it. The console uses this same
API; there is no other one.

## Access

An administrator makes a token under **Users and tokens**, with a role, a highest data classification and an end date.

```bash
curl -H "Authorization: Bearer $DAF_TOKEN" https://ai.example.com/api/v1/overview
```

People and tokens have the same roles, also with [single sign-on](single-sign-on.md):

| | `viewer` | `auditor` | `operator` | `admin` |
|---|---|---|---|---|
| Name in Finnish | Lukija | Auditoija | Käyttäjä | Ylläpitäjä |
| Read the state, nodes, workloads, jobs and results | yes | yes | yes | yes |
| Read the audit log, the users and the tokens (never their secrets) | | yes | | yes |
| Submit, cancel, retry and delete jobs; pause, resume and stop nodes; acknowledge notifications | | | yes | yes |
| Enroll, change and revoke nodes; approve workloads; manage users and tokens | | | | yes |
| Data that a person sees | internal | internal | restricted | restricted |

The auditor is beside the operator, not a step below it: it changes nothing except its own name and language. A token sees
data up to its own highest classification, whatever its role is. In the audit log the line of a job with more sensitive
data stays, but its details are only `{"withheld": true}`.

`x-role` in the contract tells the role of every operation: `viewer` is for everyone, the others for that role and
`admin`. Give a program an `operator` token with the lowest
classification that is enough.

## Submit, wait, read

```bash
# 1. Submit. The same Idempotency-Key gives the same job, so a request can be sent again safely.
id=$(curl -sf -H "Authorization: Bearer $DAF_TOKEN" -H 'Content-Type: application/json' -H 'Idempotency-Key: report-2027-01' \
  -d @examples/jobs/multi-agent.json "$DAF_URL/api/v1/jobs" | jq -r .id)

# 2. Wait. Ask every few seconds, or follow GET /api/v1/events (server-sent events tell what changed).
curl -sf -H "Authorization: Bearer $DAF_TOKEN" "$DAF_URL/api/v1/jobs/$id" | jq '{status, counts}'

# 3. Read the results in the order of the items: pages of JSON, or everything as JSON Lines.
curl -sf -H "Authorization: Bearer $DAF_TOKEN" "$DAF_URL/api/v1/jobs/$id/results?format=jsonl"
```

`results` gives the last stage; `?stage=extract` gives another one. A failed item has a `status`, an `errorCode` and an
`errorMessage` in its place, so the count always matches. `mock: true` tells that a mock model made the result.

## Main operations

| | |
|---|---|
| `POST /api/v1/jobs` | Submit a batch or a pipeline ([jobs.md](jobs.md)) |
| `GET /api/v1/jobs/{id}`, `…/tasks`, `…/results` | Progress, tasks, results |
| `POST /api/v1/jobs/{id}/cancel`, `…/retry`, `DELETE …` | |
| `GET /api/v1/workloads` | What can be done, with the schemas |
| `GET /api/v1/overview`, `/nodes`, `/models`, `/queue` | The cluster now |
| `GET /api/v1/attempts`, `/stats` | History and performance |
| `GET /api/v1/summary` | A few numbers for a common start page, below |
| `GET /metrics` | For Prometheus, with a `viewer` token |
| `GET /healthz`, `/readyz` | Without signing in |

## A summary for a common start page

`GET /api/v1/summary` gives the numbers that a start page of several applications, such as
[AI Security Workbench](https://github.com/JSP-IT/ai-security-workbench), can show of this one:

```json
{ "version": 1,
  "items": [
    { "key": "nodes.online", "value": 2, "unit": "count", "of": 3, "attention": true, "path": "/nodes" },
    { "key": "jobs.open", "value": 1, "unit": "count", "attention": false, "path": "/jobs?status=queued,running" },
    { "key": "jobs.failed", "value": 0, "unit": "count", "attention": false, "path": "/jobs?status=partial,failed" },
    { "key": "enrollments.waiting", "value": 0, "unit": "count", "attention": false, "path": "/enrollment" } ],
  "keys": [ { "key": "apiToken", "name": "AI Workflow Toolkit", "expiresOn": "2027-12-27", "path": "/access" } ] }
```

| `key` | `value` | `attention` |
|---|---|---|
| `nodes.online` | Nodes that are connected and take tasks, `of` all approved ones | There is none, or an approved node has been away for more than a day |
| `jobs.open` | Jobs that have not ended | never |
| `jobs.failed` | Jobs that ended in the last 24 hours and failed, also those that failed only in part. The page lists the older ones too, newest first | There is one |
| `enrollments.waiting` | Computers that wait for an approval; only for an administrator | There is one |

`keys` has the API tokens that work and have an end, only for an administrator, who can make new ones. The day is in UTC.
`path` is the page of the console that shows the same things.

Normally no other address can read the API in a browser. `SUMMARY_ORIGIN=https://workbench.example.com` lets the pages of
that one address read this operation with the session of the person who is signed in here. This is why it is safe:

- The answer has only numbers, days and the names that an administrator gave to API tokens: no secrets, no names of people,
  jobs or nodes, and nothing that the person could not see in the console.
- Only this path, only `GET` and only exactly that address. Requests that need a preflight, all changes among them, are
  refused as before.
- The cookie stays `SameSite=Strict`. So the browser sends it only when both addresses are under the same site, such as
  `workbench.example.com` and `daf.example.com`.
- Asking again and again does not make the session longer: it ends 12 hours after signing in.

Without a session the answer is 401, and that address can read it too, so the page can ask the person to sign in.

## Errors

`application/problem+json` with a `code` for programs and a `detail` for people:

```json
{ "type": "about:blank", "title": "Unprocessable Entity", "status": 422, "code": "invalid", "detail": "item 3: input: text is missing" }
```

| Status | |
|---|---|
| 400, 422 | The request is wrong; sending it again does not help |
| 401, 403 | No valid token, or the role is not enough |
| 404 | Not there, or more sensitive than the token may see |
| 409 | Does not fit the present state, or the same `Idempotency-Key` with another request |
| 413 | Over 64 MB |
| 429 | Too many failed sign-ins; `Retry-After` tells when |

## Clients

- **Go:** package `github.com/JSP-IT/distributed-ai-framework/client`.
- **Command line:** `dafctl`, see `dafctl help`.
- **Others:** generate one from the contract. Browser sessions use a cookie, and every change then needs the header
  `X-Requested-With`; programs should use a token.

## Compatibility

Before version 1.0 a minor version may change the API; the changelog tells how. New fields can appear at any time, so
ignore the ones you do not know.
