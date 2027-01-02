# Installation

You need one controller with PostgreSQL 18, and an agent on every computer that takes part. The agent is installed by
the owner of that computer, or with the owner's permission. Nothing installs it from a distance.

Until the first release, build the programs yourself with `scripts/package.sh <folder>`; it makes the same archives that
the [releases](https://github.com/JSP-IT/distributed-ai-framework/releases) will have. Check a downloaded archive with
`sha256sum --check --ignore-missing SHA256SUMS`.

[Controller](#controller) · [Joining](#a-computer-joins) · [Linux](#agent-on-linux) · [Windows](#agent-on-windows) ·
[macOS](#agent-on-macos) · [Docker](#agent-in-docker) · [Raspberry Pi](raspberry-pi.md)

## Controller

With Docker Compose:

```bash
cp .env.example .env     # fill in; the file tells how to make each secret
docker compose up -d
```

- Open <http://localhost:8520>, sign in with the first administrator, then remove `DAF_ADMIN_PASSWORD` from `.env`.
- For agents on other computers set `DAF_GRPC_BIND=0.0.0.0` and put the names or addresses that they use into
  `DAF_GRPC_NAMES`, for example `ai.example.com,192.0.2.10`. Only port **8521** must be reachable for them.
- For people on other computers put a reverse proxy with HTTPS in front of port **8520**, and set `DAF_PUBLIC_URL` and
  `DAF_TRUST_PROXY=true` ([what it trusts](configuration.md#controller)). The proxy must not collect the answers of
  `/api/v1/events` before it sends them on. Do not send port 8521 through a proxy that ends TLS: the agents talk mutual
  TLS with the controller itself.

Without containers: install PostgreSQL 18, make a database, put the settings of [configuration.md](configuration.md) into
`/etc/daf-controller/controller.env` and use `systemd/daf-controller.service`. An administrator can also be made with
`daf-controller create-admin you@example.com`.

**Backup:** the database (`pg_dump`) and, in another place, `DAF_SECRET_KEY`. Without the key all nodes must enroll again.
**Update:** back up, then start the new version; it updates the database by itself. An older version refuses a newer
database. Update the controller before the agents.

## A computer joins

1. An administrator makes a token under **Enrollment** (or `dafctl enroll-token --label "Office PC"`). It works once, for
   24 hours, and has the fingerprint of the controller's own authority.
2. The owner writes the configuration, reads the limits through, sets `consent.accepted: true` and their name, and runs
   `daf-agent check`. It shows what the computer would report and which limits are in force, without a connection.
3. `daf-agent enroll` asks for the token and shows the fingerprint of the new key.
4. The administrator compares the fingerprint with the one in the console and approves.

A new node may see data up to *internal*. To let it see *confidential* data, both the owner (`maxClassification` in
`agent.yaml`) and an administrator (the node's page) must allow it.

The owner's commands work on the computer itself, also without a connection:

| Command | |
|---|---|
| `daf-agent status` | What it does now, for which workload, and why it takes no tasks |
| `daf-agent pause` | Finish the running tasks, take no new ones |
| `daf-agent stop-tasks` | Stop all tasks at once |
| `daf-agent resume` | Take tasks again |
| `daf-agent leave` | Forget the membership and the key |

Changes under `limits` take effect within a second, without a restart.

### A computer that was off for over 30 days

The certificate of a node lasts for 30 days (`DAF_NODE_CERT_DAYS`), and the agent renews it while it is connected. After a longer
break the controller does not accept the node any more. The agent's log and `daf-agent status` tell it. To join again:

1. An administrator makes a new token under **Enrollment**, and revokes the old node.
2. On the computer, as the same user as at the first time:

   ```bash
   daf-agent leave
   daf-agent enroll                              # asks for the new token and waits for the approval
   daf-agent resume                              # leaving stopped the tasks
   ```

3. Restart the agent, for example with `systemctl restart daf-agent`.

The configuration and its limits stay. What an administrator had set for the old node, such as its labels, limits and highest
classification, is set again for the new one. In Docker run `docker exec daf-agent daf-agent leave` and `docker exec daf-agent daf-agent
resume`, then remove the container and start a new one on the same volume with the new token in `DAF_ENROLL_TOKEN`.

## Agent on Linux

x64 and ARM64, systemd. As root, in the folder of the archive:

```bash
install -m 0755 daf-agent /usr/local/bin/
useradd --system --home-dir /var/lib/daf-agent --shell /usr/sbin/nologin daf-agent
install -d -o daf-agent -g daf-agent -m 0700 /var/lib/daf-agent
daf-agent init                                  # writes /etc/daf-agent/agent.yaml
nano /etc/daf-agent/agent.yaml                  # controller, limits, providers, consent
daf-agent check
daf-agent enroll                                # asks for the token and waits for the approval
install -m 0644 systemd/daf-agent.service /etc/systemd/system/
systemctl daemon-reload && systemctl enable --now daf-agent
daf-agent status
```

- Tasks run without a network when the system allows user namespaces. `daf-agent status` shows `Isolation:
  process+network-namespace` or only `process`. Ubuntu 24.04 and newer forbid them for programs without an AppArmor
  profile, so there the plain service shows `process`.
- `idleOnly` needs a desktop session that logind knows, or terminals. When nobody can tell whether the computer is used,
  the agent takes it to be in use.
- An API key for a provider: `install -o root -g daf-agent -m 0640 key /etc/daf-agent/cloud-key`.

**Update:** replace `/usr/local/bin/daf-agent` and run `systemctl restart daf-agent`. Running tasks go back to the queue.

**Remove:**

```bash
daf-agent leave
systemctl disable --now daf-agent
rm -r /etc/systemd/system/daf-agent.service /usr/local/bin/daf-agent /etc/daf-agent /var/lib/daf-agent
userdel daf-agent
```

Then an administrator revokes the node in the console.

## Agent on Windows

> Built, but not yet tried on a real Windows computer.

Windows 10, 11 or Server, x64. Unpack the archive and open PowerShell **as an administrator** in its folder:

```powershell
powershell -ExecutionPolicy Bypass -File .\install.ps1
```

The script asks before it changes anything. It copies the program to `C:\Program Files\daf-agent`, makes a service with
an account of its own (`NT SERVICE\daf-agent`), closes `C:\ProgramData\daf-agent` from other users and writes the
configuration there. It does not start the service; it prints the next steps: configuration, `check`, `enroll`, start.

- The service has no session of its own, so it cannot see whether somebody uses the computer: with `idleOnly` it takes no
  tasks. Use `schedule` instead.
- The temperature is not measured, and tasks have no separate network or files ([hardware.md](hardware.md)).
- **Update:** `Stop-Service daf-agent`, replace the program, `Start-Service daf-agent`.
- **Remove:** run `daf-agent.exe leave` and `uninstall.ps1`, then revoke the node in the console.

## Agent on macOS

> Built, but not yet tried on a real Mac.

Apple silicon and Intel. As an administrator, in the folder of the archive:

```bash
sudo install -m 0755 daf-agent /usr/local/bin/
sudo sysadminctl -addUser _dafagent -roleAccount -UID 480 -home /usr/local/var/daf-agent -shell /usr/bin/false
sudo install -d -o _dafagent -m 0700 /usr/local/var/daf-agent
sudo daf-agent init                             # writes /usr/local/etc/daf-agent/agent.yaml
sudo nano /usr/local/etc/daf-agent/agent.yaml
sudo daf-agent check
sudo daf-agent enroll
sudo install -m 0644 -o root -g wheel launchd/com.jsp-it.daf-agent.plist /Library/LaunchDaemons/
sudo launchctl bootstrap system /Library/LaunchDaemons/com.jsp-it.daf-agent.plist
```

Choose another number than 480 if `dscl . -list /Users UniqueID` shows it in use. The program is not signed or notarized
yet, so macOS may stop a downloaded copy; remove the mark with `xattr -d com.apple.quarantine daf-agent` after you have
checked its checksum.

**Update:** replace the program, then `sudo launchctl kickstart -k system/com.jsp-it.daf-agent`.

**Remove:**

```bash
sudo daf-agent leave
sudo launchctl bootout system/com.jsp-it.daf-agent
sudo rm -r /Library/LaunchDaemons/com.jsp-it.daf-agent.plist /usr/local/bin/daf-agent /usr/local/etc/daf-agent /usr/local/var/daf-agent
sudo sysadminctl -deleteUser _dafagent
```

## Agent in Docker

Good for a server that already runs its AI runtime in a container.

```bash
docker build -f deployment/Dockerfile --target agent -t daf-agent .
docker run -d --name daf-agent --restart unless-stopped --read-only --tmpfs /tmp:mode=1777 --cap-drop ALL \
  --security-opt no-new-privileges --memory 2g -e DAF_ENROLL_TOKEN \
  -v "$PWD/agent.yaml:/etc/daf-agent/agent.yaml:ro" -v daf-agent:/var/lib/daf-agent daf-agent
docker logs daf-agent                           # the key's fingerprint
docker exec daf-agent daf-agent status
```

Give the token in the variable `DAF_ENROLL_TOKEN` of your shell; it is needed only for the first start. When something
else makes the token later, as in a Compose installation, set `DAF_ENROLL_TOKEN_FILE` to a file on a mounted volume: the
agent waits until the file is there and has the token, and says so in its log. The user 65532 of the image must be able to
read it. Delete the file when the node has joined.

The agent measures the memory of the container, not of the computer. Docker's default settings do not allow the separate
network for tasks.
