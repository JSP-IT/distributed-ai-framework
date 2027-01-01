# Security policy

Please do not open a public issue for a security problem. Report it through GitHub's
[private vulnerability reporting](https://github.com/JSP-IT/distributed-ai-framework/security/advisories/new) with the
version, a description and, if possible, steps to reproduce. Do not include real documents, tokens, keys or personal
data.

Security fixes go to the latest release.

## How the framework protects the computers that take part

- **The owner decides.** The agent does nothing before its configuration says who accepted it. The owner's limits are in
  a file on that computer. The controller can only make them stricter, and the agent checks them again before every task.
- **No commands from outside.** The agent runs only the handlers that are compiled into it. There is no shell, no
  download of code, no search for other computers and no installation from the console.
- **Signed definitions.** A workload definition is data. An administrator approves it, the controller signs it with
  Ed25519, and the agent refuses one whose signature, handler or fields do not fit.
- **Separate processes.** Every task runs in a process of its own with an empty working directory, without the agent's
  environment, keys or model credentials. A time limit and a memory limit end it. A task whose
  memory peaked above the limit fails, however short the peak was. On Linux a task also gets no new privileges and cannot
  write files, and it has no network where the system allows a separate network namespace.
- **Models through the agent.** A task process asks the agent for a model. The agent decides which provider may see the
  data. A provider outside needs `external: true` and HTTPS in the owner's configuration, and the permission of the job.
  A provider that is not marked so cannot be at a public address.
- **Stopping.** The owner can pause or stop all tasks on the computer itself, also without a connection.

## How it protects the cluster and the data

- **Joining:** a one-time token, a key that is made on the node and never leaves it, and an administrator who compares
  the key's fingerprint and approves. The token has the fingerprint of the controller's own authority, so the first
  connection cannot go to another controller unnoticed.
- **Connections between nodes and the controller:** mutual TLS 1.3. The node opens the connection and needs no open
  ports. The certificates last 30 days by default and are renewed by themselves. The controller looks every one of them
  up when a session or a call begins; a revoked one stops working at once and its open session ends.
- **A node speaks only for itself:** it can finish only the tasks that it was given, once, and the result must follow the
  schema of the workload.
- **People:** passwords are hashed with argon2id and have at least 12 characters. Five wrong passwords for an account, or
  twenty from an address, stop new attempts for 15 minutes. Sessions last 12 hours in an `HttpOnly`, `SameSite=Strict`
  cookie, which is `Secure` when `DAF_PUBLIC_URL` begins with https. A changed role or password ends them.
- **Single sign-on** (optional, [how it works](docs/single-sign-on.md)): authorization code with PKCE, `state` and
  `nonce`; the signature, issuer, audience and time of every token are checked with `go-oidc`. An existing account is
  linked only through a verified email address, and a linked account takes a new address only when it is verified. If the
  account was linked to another identity before, its sessions end and its password is removed. The ID token is stored
  encrypted, for signing out, and the access token is not kept. The provider can end sessions here, and only with a token
  that it has signed. A role that changes at the provider is in use after the next sign-in, at the latest in 12 hours.
- **Programs:** API tokens with a role, a highest data classification and, if wanted, an end date. The database has only
  the hashes of tokens and sessions.
- **Authorization:** four roles, checked for every operation ([who may do what](docs/api.md#access)). An auditor reads the
  audit log, the users and the tokens without their secrets, and changes nothing. The tests go through every operation of
  the API contract with every role.
- **Data classification:** public, internal, confidential and restricted. A job goes only to nodes and providers that may
  see its classification, and someone who may not see it gets the same answer as for a job that does not exist. The
  audit log tells such a reader who did what to which job, without its name and classification.
- **Keys at rest:** the authority's key and the signing key are encrypted in the database with AES-256-GCM under
  `DAF_SECRET_KEY`.
- **Audit log:** sign-ins and changes of nodes, jobs, workloads and access. The database refuses to change or delete the
  entries.
- **Browser:** a Content Security Policy without inline scripts or styles, no framing, no caching of API answers, and a
  header that other sites cannot send in every change. With `SUMMARY_ORIGIN` one other address can read
  [a few numbers](docs/api.md#a-summary-for-a-common-start-page), and nothing else.
- **Repository:** gitleaks scans the full history on every change and weekly. Every change runs `govulncheck` on the Go
  code and `npm audit` over all packages of the console. Dependabot follows both, the images and the workflow actions.

## Known limits

- A node that has been approved sees the data of the tasks that it gets, and its owner can see it too. Approve only
  computers whose owners may see the data, and use the classification for the rest.
- A node can send a wrong result on purpose. The controller checks its form, not its truth.
- The task processes run as the same user as the agent. On Windows and macOS there is only the separate process with its
  time and memory limits; files and the network are not closed off. In Docker's default settings, and on Linux systems
  that forbid user namespaces, the network is not closed off either. The console shows which one a node has, and
  `requireNetworkIsolation: true` makes a node refuse all tasks without it.
- The agent measures a task's memory five times a second. A task can go over its limit for a moment before it is stopped.
- The limits of memory and time concern the task processes. An AI runtime such as Ollama has its own memory and
  processor use, which the agent does not limit.
- Inputs and results are not encrypted in the database. Delete the inputs with `discardInputs`, or encrypt the disk.
- An administrator of the database can remove the protection of the audit log. Limit who that is.
- Text in a document can mislead a model. Treat what a model writes as a suggestion.
- The console itself has no second factor; the provider of single sign-on can have one. The counter of failed sign-ins
  starts again with the controller.
- The controller's authority cannot be replaced without enrolling the nodes again.

## Operating it

- Serve the console over HTTPS, with a reverse proxy or `DAF_HTTP_TLS_CERT` and `DAF_HTTP_TLS_KEY`, and set
  `DAF_PUBLIC_URL` to the https address. Behind one reverse proxy set `DAF_TRUST_PROXY=true`. Without it the audit log
  has the proxy's address, and twenty wrong passwords from anyone stop signing in for everybody. Never set it when port
  8520 can be reached past the proxy.
- Keep `DAF_SECRET_KEY` apart from the backups of the database: without it the nodes have to enroll again, and with both
  someone could make certificates of their own.
- Remove `DAF_ADMIN_PASSWORD` from the settings after the first start.
- Install the agent as a user of its own without administrator rights.
- The demo is for trying out only: its settings are not meant for real data.
