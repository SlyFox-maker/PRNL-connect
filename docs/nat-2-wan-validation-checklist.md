# NAT.2 WAN Validation Checklist

Status: originally prepared for manual use. A later bounded automated incident attempt is recorded in [`docs/nat-2-wan-incident.md`](nat-2-wan-incident.md). Use this checklist manually or through the approved harness only after explicit per-task authorization. It is not a release checklist.

For authorized repeat tests on Pornaul Ubuntu, use Git to fetch and checkout each exact checkpoint in the restricted account's persistent research repository, then build there. Do not send binaries through SSH. A build cache entry is keyed by full commit SHA and is reused only after embedded revision, `vcs.modified=false`, and SHA-256 checks; each run still receives a fresh isolated profile directory. Operate the headless Cores with ordinary Automation CLI commands from the Arch shell and over SSH; do not hide a failing command behind another harness layer. Workflow details are in [`docs/automated-test-infrastructure-v0.5.16.1.md`](automated-test-infrastructure-v0.5.16.1.md#git-native-remote-linux-builds).

## Prepared binaries

These standard binaries were built from clean source checkpoints with `CGO_ENABLED=0`, `-p 1`, and automatic Go VCS build information enabled. `go version -m` reports the revision and `vcs.modified=false`.

| Role | Path from NAT.2.5 worktree | Embedded `vcs.revision` | SHA-256 |
|---|---|---|---|
| NAT.2.5 Linux amd64 | `./pornaul` | `af998a3ae746a52455383b0145fa5f21176b4b2f` | `a2f67f2a5d47a47265540f14f0294801588c0bde6cae14cf823a7b81baf59f60` |
| NAT.2.5 Windows amd64 | `./pornaul.exe` | `af998a3ae746a52455383b0145fa5f21176b4b2f` | `8136a057ccdbcaa6c22fc5635a6fdeb7c828b7e9a6fb974ae804dde879ab45d6` |
| Connectivity Core Freeze R2 Linux amd64 | `./lab/artifacts/connectivity-core-freeze-r2/pornaul` | `13b8e23e1f84d23ce5007c780c58ea2ab6654fb4` | `2df382ef1777066339d6db7a3d3cd3f9481b594d095f3f0481bd4ff0becfea20` |
| Connectivity Core Freeze R2 Windows amd64 | `./lab/artifacts/connectivity-core-freeze-r2/pornaul.exe` | `13b8e23e1f84d23ce5007c780c58ea2ab6654fb4` | `7bd5f1fbe44a0cd052e922331cde0a68b48aeb27b5ee491bed4e2344a05871c0` |
| NAT.2.5 laboratory Linux amd64 | `./lab/artifacts/pornaul-lab-nat25` | `af998a3ae746a52455383b0145fa5f21176b4b2f` | `0c43471148d4a29a01720da9089393a2207120310f6210335c2ac9ba10ca7920` |

The R2 binaries were built from the existing clean worktree at the peeled `connectivity-core-freeze-r2` tag commit. The tag remains unchanged. The existing lab artifacts were preserved; the new lab binary has its own name. All binaries under `lab/artifacts/` and the root `pornaul` names are ignored by Git. Do not use `pornaul-lab-nat25` on WAN.

The standard Linux and Windows binaries were checked for the lab-only provider, lab-build help marker, and trace-path marker; none were present. The laboratory binary contains the expected lab markers. Standard-build unit tests also verify that lab configuration and environment-based trace activation are unavailable. Windows was cross-compiled and inspected, not executed on a physical Windows host.

Verify any copied binary before each manual run:

```sh
sha256sum pornaul
go version -m ./pornaul
```

On Windows PowerShell:

```powershell
Get-FileHash .\pornaul.exe -Algorithm SHA256
go version -m .\pornaul.exe
```

The CLI displays application version `0.5.15`; the exact source checkpoint is embedded separately in Go build info as `vcs.revision`.

## Isolated test profiles

Create a fresh task-owned configuration root on each test computer. Keep it for the whole manual matrix and use only named test profiles. Never use `default`, an existing user profile, or the user's ordinary config root. Keep the environment override in the same shell that runs all `pornaul` commands.

Linux:

```sh
export XDG_CONFIG_HOME="$(mktemp -d)"
chmod 700 "$XDG_CONFIG_HOME"
printf 'Task-owned profile root: %s\n' "$XDG_CONFIG_HOME"
```

Windows PowerShell:

```powershell
$taskConfig = Join-Path $env:TEMP ("prnl-nat2-wan-" + [guid]::NewGuid().ToString("N"))
New-Item -ItemType Directory -Path $taskConfig | Out-Null
$env:APPDATA = $taskConfig
Write-Output "Task-owned profile root: $taskConfig"
```

The root override is process-local to that shell. Use a distinct new root for a cold-Genesis pair. For mixed-version compatibility, keep the same task-owned profile for each participant while switching binaries, stop the prior daemon first, and never let both versions start the same profile simultaneously. Preserve these test identities until all comparisons and rollback checks are complete.

Start a profile in a dedicated terminal and leave it running:

```sh
./pornaul daemon start --profile nat2-arch --headless
```

```powershell
.\pornaul.exe daemon start --profile nat2-windows --headless
```

For R2, use `./lab/artifacts/connectivity-core-freeze-r2/pornaul` or its `.exe` counterpart with the same task profile after its previous daemon has stopped. Get each participant's Peer ID with `pornaul --profile <name> status --json` and check that both profiles have the intended binary and identity before creating an Invite.

## Interactive Invite v3 procedure

Run this once with A initiating, then repeat with B initiating. Cold Genesis requires a fresh profile on each side and no pre-existing peer history. Pin the expected responder Peer ID in the Invite. Transfer token files only through the participants' agreed private out-of-band channel; do not paste token values into logs, issues, or this repository.

Initiator A creates a pinned Invite:

```sh
./pornaul --profile <profile-a> invite create v3 <peer-id-b> --output invite-a-to-b.v3 --json
```

Responder B imports the Invite, explicitly accepts the displayed session, and exports the Accept:

```sh
./pornaul --profile <profile-b> invite import v3 --input invite-a-to-b.v3 --json
./pornaul --profile <profile-b> invite accept v3 <session-id> --output accept-b-to-a.v3 --json
```

Initiator A imports the Accept and waits for authenticated completion:

```sh
./pornaul --profile <profile-a> invite import-accept v3 --input accept-b-to-a.v3 --json
./pornaul --profile <profile-a> wait peer-connected <peer-id-b> --timeout 5m --json
./pornaul --profile <profile-a> session status v3 --json
```

Use the equivalent `.\pornaul.exe` or R2 binary path on Windows. The pinned responder needs no separate responder-ID confirmation. Do not bypass an explicit accept or any displayed consent action.

## Manual checks after Invite completion

On both peers, confirm the expected authenticated Peer ID and `proof_state=completed` / authenticated session outcome in `session status v3 --json`. Then inspect the negotiated path and application behavior:

```sh
./pornaul --profile <profile-a> status --json
./pornaul --profile <profile-a> connections --json
./pornaul --profile <profile-a> ping <peer-id-b> --timeout 30s --json
./pornaul --profile <profile-a> chat send <peer-id-b> --message "NAT.2 manual validation A to B" --json
```

Repeat Ping and Chat from B to A. Record whether the authenticated connection is Direct or Relay, its transport, direction/dialer where the CLI exposes it, Control readiness, proof state, and elapsed time. If no session proof completes, mark the application checks `SKIPPED`; do not treat an invitation candidate or STUN mapping observation as a successful connection.

For controlled-disconnect Recovery, use a completed test session, issue `disconnect <peer-id>` from one test profile, then use the bounded `wait peer-connected` command and inspect `connections --json` again. Record the resulting authenticated path and transport. If testing restart Recovery, stop and restart only the named task profile with the same binary and task config root. Do not kill processes by broad name or change router/firewall settings as part of this checklist.

## Required comparison matrix

| Pair | Version placement | Invite direction | Required scenarios |
|---|---|---|---|
| Arch Linux Mexico ↔ Ubuntu Pornaul Russia | NAT.2.5 on both | Arch→Ubuntu and Ubuntu→Arch | Cold Genesis, proof, Direct/Relay, Control, Ping, Chat, controlled-disconnect Recovery |
| Windows Mexico ↔ Ubuntu Pornaul Russia | NAT.2.5 on both | Windows→Ubuntu and Ubuntu→Windows | Cold Genesis, proof, Direct/Relay, Control, Ping, Chat, controlled-disconnect Recovery |
| Arch Linux Mexico ↔ Ubuntu Pornaul Russia | NAT.2.5 on Arch / Freeze R2 on Ubuntu | Both Invite directions | Mixed-version v3 compatibility, proof, path, applications, Recovery |
| Arch Linux Mexico ↔ Ubuntu Pornaul Russia | Freeze R2 on Arch / NAT.2.5 on Ubuntu | Both Invite directions | Reverse version placement, same checks |
| Windows Mexico ↔ Ubuntu Pornaul Russia | NAT.2.5 on Windows / Freeze R2 on Ubuntu | Both Invite directions | Mixed-version compatibility, same checks |
| Windows Mexico ↔ Ubuntu Pornaul Russia | Freeze R2 on Windows / NAT.2.5 on Ubuntu | Both Invite directions | Reverse version placement, same checks |

If Direct is unavailable but an authorized Relay path is available, record authenticated Relay success separately and verify Relay preservation after failed Direct upgrade. If Relay is unavailable, mark that case `NOT_AVAILABLE`; do not force a Relay or alter policy to manufacture a pass. Record `NOT_RUN`, `TIMEOUT`, `INCONCLUSIVE`, or `FAIL` precisely and keep hypotheses separate from observations.

## Results record and stop conditions

For every run, record the binary SHA-256 and embedded revision on both peers, OS, task profile name (not identity contents), Invite direction, whether the expected Peer ID matched, session proof, authenticated Direct/Relay classification, transport, Control, bidirectional Ping/Chat, Recovery result, elapsed time, and failure category. Do not record raw Peer IDs, private keys, Invite/Accept tokens, full addresses, or user traffic in the shared report.

Stop on unexpected identity, failed authentication, missing consent, unexpected policy/configuration, or evidence that a production profile was selected. Stop after the separately agreed manual attempt budget. Keep R2 binaries and task identities available for rollback; do not overwrite profiles, remove worktrees, merge, push, release, start NAT.3, or involve additional users before Freeze R3.
