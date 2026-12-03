# PRNL Chat Protocol 1.0

`/pornaul/chat/1.0.0` is a one-to-one application protocol carried by streams on the existing authenticated libp2p Host. Chat does not create a listener, a second Host, a coordinator, or a route through arbitrary peers. Direct TCP, direct QUIC, and Circuit Relay v2 use the same secure libp2p connection model.

## Wire format

Each stream carries one frame: a four-byte unsigned big-endian JSON byte length followed by exactly that many UTF-8 JSON bytes. The frame is capped at 32 KiB. The receiver rejects zero or oversized lengths, invalid UTF-8/JSON, unknown JSON fields, and trailing JSON data. Each stream has a 12-second deadline and is closed after one request and its acknowledgement.

The v1 JSON envelope contains:

- `version`: `1.0.0`.
- `id`: a cryptographically random 128-bit message identifier encoded as 32 lowercase hexadecimal characters.
- `type`: `message` or `ack`.
- `payload`: message text for `message` frames, limited to 4 KiB of valid UTF-8.
- `timestamp`: sender timestamp on a message frame.
- `accepted` and `code`: acknowledgement outcome.

The envelope has no sender Peer ID. The receiver uses the authenticated `RemotePeer` on the stream connection as the sender identity. An acknowledgement echoes the message ID and is accepted only when the version, type, and ID match the request. `Delivered` means the remote Chat service validated and stored the message in its bounded local memory before replying. It does not mean that a person read it.

Unsupported versions and message types receive a negative acknowledgement when the request envelope is safe to answer. Malformed frames are reset. Connection, dial, stream, and acknowledgement errors leave the outgoing message `Failed`; the protocol has no offline queue or automatic message replay.

## Resource and privacy bounds

- At most 32 incoming streams are processed at once per node.
- An authenticated peer may submit at most 60 accepted messages per minute; all peers together are limited to 300 per minute.
- The deduplication cache holds at most 2,048 `(Peer ID, Message ID)` records for up to 30 minutes. Repeated identical messages are acknowledged without being stored again. Reusing an ID with different contents is rejected.
- In-memory history holds at most 64 conversations, 50 messages per conversation, 1,024 messages total, and 2 MiB of UTF-8 payload. It is discarded when the Core process exits and is never written to disk or distributed.
- Chat payloads are absent from Core snapshots, generic network events, peer registry, Control Protocol, DHT, and ordinary diagnostics. An explicit `chat history` request returns message contents.
- Terminal rendering maps control characters to visible text. The stored and transmitted payload remains unchanged. Automation human history applies the same display sanitization; JSON history retains the exact message payload as JSON data.

Libp2p's authenticated encrypted connection protects a Chat stream in transit, including when Circuit Relay v2 forwards it. A relay forwards the secure circuit traffic and does not terminate the endpoint Chat stream. This is a protocol property; it is not an end-to-end audit of arbitrary third-party hosts.

## Core, TUI, and local automation

`internal/chat` owns framing, validation, rate limits, deduplication, and bounded process-local conversations. `internal/node` registers the service on its already-running Host and closes it before closing that Host. `internal/tui` consumes its bounded payload-free event channel and asks the service for history only for the selected conversation.

Automation uses the existing per-profile local API and operates on the already-running Core:

```sh
./pornaul chat send <peer-id> --message "Привет · Hola · hello" --profile lab
printf 'message from stdin' | ./pornaul chat send <peer-id> --input - --profile lab --json
./pornaul chat list --profile lab
./pornaul chat history <peer-id> --profile lab
```

`--message` and `--input` are mutually exclusive. File/stdin input is read as exact UTF-8 bytes without newline normalization and must fit the 4 KiB message limit. `chat send` does not print the message contents; `chat history` is the explicit content-reading command. No public management endpoint is added.
