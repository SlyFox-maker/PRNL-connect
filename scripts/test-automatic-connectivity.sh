#!/bin/sh
# Run three real CLI processes without a TUI command or an SSH tunnel.
set -eu

binary=${1:-./pornaul}
if [ ! -x "$binary" ]; then
	printf 'Executable Pornaul binary required: %s\n' "$binary" >&2
	exit 2
fi

tmp=$(mktemp -d "${TMPDIR:-/tmp}/prnl-auto-connect.XXXXXX")
c_pid=
b_pid=
a_pid=
cleanup() {
	for pid in "$a_pid" "$b_pid" "$c_pid"; do
		if [ -n "$pid" ]; then
			kill -INT "$pid" 2>/dev/null || true
		fi
	done
	for pid in "$a_pid" "$b_pid" "$c_pid"; do
		if [ -n "$pid" ]; then
			wait "$pid" 2>/dev/null || true
		fi
	done
	rm -rf "$tmp"
}
trap cleanup EXIT HUP INT TERM

wait_for() {
	pattern=$1
	file=$2
	seconds=$3
	i=0
	while [ "$i" -lt "$seconds" ]; do
		if grep -Fq "$pattern" "$file" 2>/dev/null; then
			return 0
		fi
		if ! kill -0 "$c_pid" 2>/dev/null; then
			cat "$file" >&2
			return 1
		fi
		sleep 1
		i=$((i + 1))
	done
	cat "$file" >&2
	return 1
}

"$binary" -headless -identity "$tmp/c.key" -bootstrap -relay-diagnostic \
	-listen /ip4/127.0.0.1/tcp/0 -listen /ip4/127.0.0.1/udp/0/quic-v1 >"$tmp/c.log" 2>&1 &
c_pid=$!
wait_for 'Active listening addresses:' "$tmp/c.log" 20
c_id=$(sed -n 's/^Peer ID: //p' "$tmp/c.log" | head -n 1)
c_addr=$(sed -n '/Active listening addresses:/,$s/^[[:space:]]*//p' "$tmp/c.log" | grep '/udp/.*/quic-v1' | head -n 1)
if [ -z "$c_id" ] || [ -z "$c_addr" ]; then
	cat "$tmp/c.log" >&2
	printf 'Could not read coordinator Peer ID and QUIC address.\n' >&2
	exit 1
fi

"$binary" -headless -identity "$tmp/b.key" -bootstrap-peer "$c_addr" -relay-diagnostic \
	-listen /ip4/127.0.0.1/tcp/0 -listen /ip4/127.0.0.1/udp/0/quic-v1 >"$tmp/b.log" 2>&1 &
b_pid=$!
wait_for 'Peer ID:' "$tmp/b.log" 20
b_id=$(sed -n 's/^Peer ID: //p' "$tmp/b.log" | head -n 1)
if [ -z "$b_id" ]; then
	cat "$tmp/b.log" >&2
	exit 1
fi

# A blocks ordinary connections to B. Only the bounded local-diagnostic
# coordination dial may lift that gate, and no manual coordinate command is sent.
"$binary" -headless -identity "$tmp/a.key" -bootstrap-peer "$c_addr" -relay-diagnostic \
	-relay-block-direct "$b_id" -listen /ip4/127.0.0.1/tcp/0 -listen /ip4/127.0.0.1/udp/0/quic-v1 >"$tmp/a.log" 2>&1 &
a_pid=$!
wait_for 'Peer ID:' "$tmp/a.log" 20

i=0
while [ "$i" -lt 90 ]; do
	if grep -Fq "Connection coordination connected:" "$tmp/a.log" || grep -Fq "Connection coordination connected:" "$tmp/b.log"; then
		break
	fi
	if ! kill -0 "$a_pid" 2>/dev/null || ! kill -0 "$b_pid" 2>/dev/null || ! kill -0 "$c_pid" 2>/dev/null; then
		break
	fi
	sleep 1
	i=$((i + 1))
done
if [ "$i" -ge 90 ] || ! grep -Fq 'Ping succeeded:' "$tmp/a.log"; then
	cat "$tmp/a.log" >&2
	cat "$tmp/b.log" >&2
	cat "$tmp/c.log" >&2
	printf 'Automatic CLI coordination or Ping did not complete within 90 seconds.\n' >&2
	exit 1
fi

printf 'Automatic CLI coordination succeeded without a manual command.\n'
grep -E 'Connection coordination connected:|Peer connected:|Ping succeeded:' "$tmp/a.log" || true
printf 'A Peer ID: %s\nB Peer ID: %s\nC Peer ID: %s\n' "$(sed -n 's/^Peer ID: //p' "$tmp/a.log" | head -n 1)" "$b_id" "$c_id"
