# PRNL CONNECT Invitation Guide

This guide describes the invitation commands available in the current mainline source. In a TTY dashboard, press `:` to open the command row. Press `Esc` to close it. Commands and reviews appear in the dashboard; invite tokens are redacted from command history.

## 1. Quick start

Start PRNL on both computers and create or select a profile. At least one usable connection path must exist: a reachable direct endpoint, a Relay path, or another supported entry point. An invitation supplies signed or versioned dial hints; it does not create network reachability by itself.

NAT.7.2 is integrated in `main` at `5be8799`; compact signed Interactive Invite v7 is the default. On A, enter:

```text
invite
```

This creates a v7 Invite carrying the bounded v6.1 connectivity portfolio when it has eligible evidence. Send the complete URI to B. B enters `connect <URL>`, reviews the full signer Peer ID, and explicitly accepts. When a fresh authenticated contact route is available, the signed Accept returns automatically and the Fast Path can start without a readiness exchange. Without that route, the existing Interactive Fallback uses signed Accept and candidate revision values through the same `connect <URL>` flow; the measured delayed WAN case used three OOB values total (Invite, Accept, revision). Authentication and target session proof remain required; predictions and endpoint candidates remain unverified hints.

The signed v7 parent Invite is valid for 90 minutes. The active connectivity window is at most 120 seconds once the participants are ready. Individual candidates and ICE/WebRTC/prediction observations can expire much sooner; that does not expire the parent Invite or require creating another one. PRNL uses a fresh signed update through the same session when a valid path permits automatic exchange, or the same `connect <URL>` review flow when Interactive fallback is needed. It skips expired observations rather than extending their freshness.

The Automation CLI uses the same lifecycle: `pornaul --profile alice invite --output invite.txt --json`; B uses `connect --input invite.txt --json`, reviews `identity_confirmation_required`, then repeats with `--confirm-peer <FULL_PEER_ID> --output accept.txt`. A processes the Accept with `connect --input accept.txt --confirm-peer <FULL_PEER_ID> --output update.txt --json`; B processes that revision with the same `connect` command and outputs readiness; A processes readiness and returns the acknowledgement; B processes the acknowledgement and starts the shared attempt. Each value is a complete signed URI, and all exchange steps use the same `connect` command. Short-lived connectivity hints keep only their signed remaining freshness; if out-of-band exchange is delayed past expiry, stale hints are skipped. No predictor or transport command is needed.

Explicit protocol commands remain available: `invite v4`, `invite v5`, and `invite v6`; CLI `invite create v1|v2|v3` selects legacy formats. The TUI's short `invite v3` remains the one-way Advanced Invite v2 workflow. Existing v1–v6 wire formats are unchanged.

For the legacy one-way invitation, participant A can still enter:

```text
invite v3
```

Send the complete URI to participant B. On B:

```text
connect <URI>
```

Review the full signed Peer ID and choose **Y/Enter** to authorize the bounded connection attempt, or **Esc** to cancel. This one-way UX uses the existing signed Advanced Invite v2 format. It needs one token handoff and no Accept or Session ID. The signature authenticates the issuer's claims, not endpoint reachability; the resulting libp2p connection still authenticates the actual peer identity.

For the NAT.3 unpinned distributed-coordination flow, create an actual v4 Invite with:

```text
invite v4
```

PRNL gathers current local candidates and any available entries from explicitly opted-in coordinators. You do not choose a Peer ID, coordinator, endpoint, or transport. Send the complete Invite URI to B. B uses the same command:

```text
connect <URL>
```

The TUI verifies the signed Invite, shows the full initiator Peer ID, and waits for **Y/Enter** or **Esc**. After acceptance, PRNL creates and copies a signed Accept for B to return to A. A enters `connect <URL>` with that Accept, reviews the full responder Peer ID, and confirms. Coordinator discovery, grants, candidate selection, Direct/Relay fallback, authentication, and session proof run automatically in Core. Coordinator connectivity alone never completes the Invite. This is an engineering-stage workflow; see the [NAT.3 plan](docs/nat-3-distributed-coordination-plan.md) for current implementation and validation status.

For headless Automation CLI, `invite v4 --output FILE --json` creates the same v4 format. `connect <URL>` first returns `identity_confirmation_required` with the full signed participant Peer ID and performs no acceptance or dial; repeat that same command with `--confirm-peer <FULL_PEER_ID>`. The Accept may be written with `--output FILE`. This keeps confirmation in the existing `connect` command rather than adding a separate coordination or Accept command.

For the legacy timestamp-free session format with optional identity pinning, use Interactive Invite v3 below.

## 2. Choosing a connection method

| Method | Use it when | Manual transfers | User review |
|---|---|---:|---|
| Full multiaddress | You already have one complete libp2p address | 1 address | The user invoked the dial directly |
| Connect Link v1 | You have a peer ID with one or more portable address hints | 1 link | Address hints are parsed, then dialed |
| Advanced Invite v2 / TUI `invite v3` | You want a signed, expiring one-way invitation | 1 Invite | Receiver reviews signer before dial |
| Interactive Invite v1 | You need the legacy three-message exchange | 3 token handoffs | Receiver reviews Invite and Confirm |
| Interactive Invite v2 | You want the existing signed two-message exchange | 2 token handoffs | Receiver accepts Invite; initiator imports Accept |
| Interactive Invite v3 | You want the timestamp-free session flow, explicit Accept, and optional responder pinning | 2 token handoffs while candidates stay fresh | Explicit Invite acceptance; unpinned responder identity confirmation |
| Interactive Invite v4 (NAT.3 feature branch) | You want automatic coordinator-assisted Genesis with no pre-shared recipient ID | 2 token handoffs | Explicit Invite acceptance and full Peer ID confirmation on both sides |

If a session's candidates become stale, a signed Candidate Update may require one additional out-of-band transfer. It does not extend the old candidates or change the original transcript.

## 3. Connect with a multiaddress or Connect Link v1

Paste the complete full multiaddress ending in `/p2p/<Peer-ID>`, or a Connect Link v1 URI:

```text
connect /ip4/203.0.113.25/udp/4101/quic-v1/p2p/<Peer-ID>
connect prnlconnect://invite/v1/<Peer-ID>?addr=...&transport=auto
```

The address or link must contain a compatible endpoint. PRNL adds the validated hint and attempts to connect; libp2p authenticates the peer during the connection. A Connect Link is not a signed reachability claim. If dialing fails, check that the address is current and externally usable, then try an Advanced Invite or Interactive Invite with a supported path.

To create a Connect Link from a selected peer in the topology, select the peer and use the existing invite/copy action. A standard `invite v1` can only be created when Snapshot contains a confirmed public or relay entry point.

## 4. Advanced Invite v2 and the simple TUI `invite v3`

In the TUI, both `invite v2` and `invite v3` create the existing signed Advanced Invite v2 envelope. `invite v3` is the short, one-way user workflow; it is **not** a new wire protocol version.

1. A runs `invite v3` and sends the full URI.
2. B runs `connect <URI>`.
3. B reviews the full signer Peer ID and chooses **Y/Enter** to dial, or **Esc** to cancel.
4. B checks the Peers/Overview state and runs `ping <peer-number-or-id>`.

The URI is finite and signed. Its candidates are hints and can be stale or unreachable. The receiving user explicitly authorizes the connection. The live connection must authenticate the peer ID that was reviewed. No Accept token or Session ID is needed. Because this is the existing Advanced Invite v2 format, it remains timestamp-bound and does **not** inherit the timestamp-free session guarantees of Interactive Invite v3.

For automation, the production CLI has explicit multi-step verbs and uses local IPC to an already running profile. Interactive v3 example:

```sh
./pornaul --profile alice invite create v3 'FULL_PEER_ID_FROM_B_STATUS' --output invite.txt --json
./pornaul --profile bob invite import v3 --input invite.txt --json
./pornaul --profile bob invite accept v3 'SESSION_ID_FROM_IMPORT_RESPONSE' --output accept.txt --json
./pornaul --profile alice invite import-accept v3 --input accept.txt --json
```

The Automation CLI uses local IPC and does not display a TUI review panel. For v4, it uses the same `connect <URL>` parser and consent lifecycle: an initial request returns `identity_confirmation_required` with the full Peer ID, and the user repeats that command with `--confirm-peer <FULL_PEER_ID>`. Existing explicit v1–v3 commands retain their established meanings. CLI `invite create v3` creates Interactive Invite v3; the TUI's shorter `invite v3` creates the one-way Advanced Invite v2.

## 5. Interactive Invite v1

Use v1 only for compatibility with a participant that requires the legacy exchange. It transfers Invite, Accept, then Confirm (three file/clipboard handoffs).

1. A runs `invite interactive` and sends the URI to B.
2. B runs `connect <Invite-URI>`, reviews the signed initiator Peer ID, then presses **Y/Enter**. B's existing Core creates and copies the signed Accept. **Esc** declines without creating an Accept.
3. B sends the Accept to A. A runs `connect <Accept-URI>`; A's Core creates a signed Confirm and begins its bounded checks.
4. A sends Confirm to B. B runs `connect <Confirm-URI>`, reviews the full identity and candidate summary, then explicitly presses **Y/Enter** to authorize bounded checks.
5. Check `session status`, `connections`, then Ping in both directions. Chat can be tested on the existing Chat tab after a live connection.

If validation reports expiry or an invalid signature, create a fresh Invite. Do not edit or extend a signed token.

## 6. Interactive Invite v2

Use v2 for the signed two-transfer legacy session. A creates it with `invite interactive-v2`.

1. A sends the Invite to B.
2. B runs `connect <Invite-URI>`, checks the full initiator Peer ID, and presses **Y/Enter** to create the signed Accept. **Esc** declines.
3. B sends Accept to A. A runs `connect <Accept-URI>` (or the legacy `session connect <Accept-URI>` command). The Core validates the transcript and runs bounded checks.
4. Check `session status`, the actual connection type, Control readiness, and Ping.

Two transfers are enough while candidates remain fresh. A stale candidate set may require a separately signed Candidate Update; see section 10.

## 7. Interactive Invite v3

Use `invite interactive-v3` for the explicit v3 session. The optional argument pins the expected responder Peer ID; it is not required to start a session.

1. A runs `invite interactive-v3 [expected-peer-id]` and sends the Invite URI to B.
2. B runs `connect <Invite-URI>`. PRNL validates the signed message and displays the full initiator Peer ID. B chooses **Y/Enter** to accept and create a signed Accept, or **Esc** to decline. Import by itself does not dial.
3. B sends the Accept URI to A. A runs `connect <Accept-URI>`.
4. For a pinned session, the signed responder identity is checked against the pin and the Core starts its bounded checks. For an unpinned Accept, A must review the exact full responder Peer ID and press **Y/Enter**; **Esc** declines.
5. Check `session status v3`, Control readiness, and the actual path. Ping both ways. The initiator's Online Proof status is session-scoped and does not prove the responder received a receipt unless the protocol reports one.

The normal flow does not require users to type a Session ID. Session IDs remain available through focused help and diagnostic commands. If several sessions need attention, use the specific session command rather than assuming which session a token belongs to.

## 8. Pinned and unpinned invitations

If A already knows B's verified Peer ID (for example, from `status` shared over a trusted channel), A can create a pinned session:

```text
invite interactive-v3 <EXACT_RESPONDER_PEER_ID>
```

Pinning restricts which responder identity is accepted. It does not prove the supplied network candidates work. Without a pin, A must compare the full Peer ID shown after importing B's signed Accept and explicitly confirm it. Never confirm an identity based only on a short display suffix.

## 9. Copy, paste, and file import

PRNL automatically offers its configured verified clipboard copy for a newly generated token. If clipboard copy is unavailable, use the token view and its Copy/Export/View actions, or export a new file:

```text
invite show latest
invite export latest <new-file-path>
```

Export refuses to overwrite an existing file. Share the entire URI unchanged; it contains public signed candidate metadata, not a private key or profile. Avoid posting it publicly because it can expose connection endpoints until it expires.

Import from a file:

```text
invite import <path>
```

In the TUI, file and raw-URI import use the same `connect` dispatcher and its normal review/consent panels. For paste, open the command row with `:` and paste the command plus complete URI, or use `connect <URI>`. A single final LF/CRLF and formatting wraps inside a recognized encoded URI component are removed safely. ASCII space and tab are removed only from that encoded component. The original text is size-limited before normalization. Decoded payload bytes are never edited or reserialized. Ordinary multiline commands, multiple tokens, unknown URI forms, and oversized input are rejected. A wrapped but damaged payload still fails the original parser/signature checks.

The same bounded normalizer is used by invitation file import and Automation CLI `--input FILE|-`. The CLI remains an explicit automation interface; it does not create a second Invite parser or a TUI consent panel.

## 10. Candidate Update

Candidate Updates are for an existing Interactive v3 session whose candidates need refreshing. They are signed, transcript-bound, sequenced, and finite-lived.

1. On the side that needs to publish fresh candidates, use:

   ```text
   invite update-v3 create <session-id>
   ```

2. Transfer the complete Update URI to the other participant.
3. The receiver runs `connect <Update-URI>`, reviews it, and presses **Y/Enter** to approve bounded checks. **Esc** leaves it pending and unapproved.

Where an authenticated shared path is available, the existing `invite update-v3 send <session-id>` can deliver it through the session mechanism. Otherwise, use a private out-of-band transfer. Importing a Candidate Update is not approval. Do not edit candidate timestamps, reuse an old sequence, or publicly distribute the token.

## 11. Linux and Windows

Start the interactive TUI with no arguments in a terminal:

```sh
./pornaul
```

On Windows:

```powershell
.\pornaul.exe
```

Use the dashboard command row (`:`) and terminal paste shortcut. Clipboard integration depends on the native Windows clipboard or installed Linux Wayland/X11 utilities; this guide does not claim that a physical clipboard or every SSH client was tested. When clipboard access is unavailable, use file export/import. Headless Automation CLI usage is available separately and does not require PTY or clipboard access.

## 12. Verify a successful connection

After an invitation action completes:

1. Check Overview/Peers for an authenticated active connection and its actual Direct or Relayed path.
2. Check that Control Protocol state is validated.
3. Run `ping <peer-number-or-id>` from each side.
4. For Interactive v3, run `session status v3` and inspect proof state without assuming a receipt was acknowledged when it is not reported.
5. If desired, send one message from the existing Chat tab.

An Invite signature, imported candidate, external STUN response, or connection attempt alone is not a successful connection.

## 13. Common errors

- **No usable candidates / failed dial:** candidates are hints, not reachability proof. For v7, complete a fresh signed revision in the same still-valid parent session when available; do not recreate an unexpired Invite only because its candidates expired. Create a new Invite only after the parent session itself expires or is otherwise unusable. Do not extend evidence TTLs.
- **Peer ID mismatch:** stop and verify the full identity with the other participant. Do not approve an unexpected identity.
- **Expired parent Invite:** create a fresh Invite. Stale v7 candidate/ICE/WebRTC hints alone do not expire its 90-minute parent; use the current session's signed refresh path. Legacy versions keep their own lifetimes.
- **Damaged signature / unsupported URI:** transfer the original complete URI again. PRNL will not repair signed content.
- **Paste rejected:** paste one token only. Use file import for multiline content; wrapping is normalized only inside supported encoded URI payload/query fields.
- **Clipboard unavailable:** export to a new file; no copy success is claimed without backend confirmation.
- **Wrong profile or no local Core:** start the intended profile; Automation CLI connects only to that already-running profile's local Core.

## 14. Focused help and diagnostics

In the TUI:

```text
help invite
help connect
help session
status
peers
connections
routes
ping <peer-number-or-id>
session status v3
```

The Automation CLI has separate, explicit subcommands and structured JSON diagnostics:

```sh
./pornaul help automation
./pornaul --profile alice status --json
./pornaul --profile alice diagnostics --json
./pornaul --profile alice invite import v3 --input invite.txt --json
```

Automation commands use local IPC and the existing running Core. Sensitive tokens are redacted from logs/diagnostics; use explicit `--output FILE` to export one.

## 15. Command reference

| TUI command | Purpose |
|---|---|
| `connect <multiaddress-or-URI>` | Connect Link, Advanced, Interactive v1/v2/v3, Accept/Confirm, or Candidate Update |
| `invite v1` | Create a Connect Link when confirmed public/relay addresses are available |
| `invite v2` | Create signed Advanced Invite v2 |
| `invite v3` | Create the simple one-way invitation using the existing Advanced Invite v2 format |
| `invite interactive` | Create legacy Interactive v1 |
| `invite interactive-v2` | Create signed Interactive v2 |
| `invite interactive-v3 [expected-peer-id]` | Create Interactive v3, optionally pinning the responder |
| `invite import <URI\|path>` | Pass a supported URI/file through the universal connect review flow |
| `invite show latest` / `invite export latest <path>` | Review or safely export the last token |
| `invite update-v3 create <session-id>` | Create a signed Candidate Update for a v3 session |
| `help invite\|connect\|session` | Show focused help |

For Automation CLI syntax, run `pornaul help automation`. In that interface `invite create v3` remains the Interactive Invite v3 operation for compatibility; the CLI uses explicit verbs and does not implement the TUI's generic `connect <URI>` review panel.
