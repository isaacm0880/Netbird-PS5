# Sustained TCP transfer diagnostics

## Confirmed hardware observations

On firmware 13.60, a 10 MiB bidirectional echo transfer completed in 4.17 s
with matching SHA-256 hashes. A later 100 MiB echo attempt returned
3,584,640 of 104,857,600 bytes before a 122 s timeout. The returned prefix
matched the source. Another 300 s attempt was interrupted after 54 s.
Web file manager uploads and downloads through a manual TCP forward on port
8888 and a Payload Manager web interface on port 8084 also worked. These
results establish application traffic through the tunnel; they do not locate
the 100 MiB stall.

## What the host tests isolate

The echo handler performs a bounded read followed by a bounded write on one
connection. A sender that writes a large file without reading echoed data
can create bidirectional backpressure: both TCP send buffers eventually fill.
A full-duplex client must read while writing. The handler now loops over
partial writes explicitly and logs each connection's start, finish, byte
counts, idle interval and read/write error. A progress line appears at most
once every 15 s per active connection. Its buffer remains 32 KiB.

The manual forwarding path uses two copying goroutines and TCP half-close.
It now records transfer errors and tears down both directions if either
direction fails. EOF still half-closes only the corresponding write side so
the other direction can finish. Tests cover 100 MiB echo, 32 MiB forwarding,
one-way forwarding, a slow receiver, interrupted echo and concurrent echo
connections. These pass on Linux host sockets and do not prove PS5 netstack
or relay performance.

## Next PS5 test

Keep the current `echo` rule and NetBird ACL for the authorized test peer.
From the NetBird-connected CachyOS Linux machine, set the **PS5 NetBird IP**:

```fish
set -l PS5_NETBIRD_IP REPLACE_WITH_DASHBOARD_IP
python3 scripts/test-overlay-tcp.py $PS5_NETBIRD_IP 19001 --mib 10 --timeout 60
python3 scripts/test-overlay-tcp.py $PS5_NETBIRD_IP 19001 --mib 100 --timeout 60
python3 scripts/test-overlay-tcp.py $PS5_NETBIRD_IP 19001 --mib 100 --timeout 60 --read-delay 0.002
```

The script reads and writes concurrently, hashes both streams, reports every
10 MiB and exits nonzero on truncation or mismatch. `--timeout` is a timeout
for each socket operation, not a guarantee that the complete test ends at
that second. Compare 100 MiB with the earlier `nc -N` pipeline. If the
full-duplex script succeeds while the pipeline stalls, client-side
backpressure is likely. If both stall, inspect the PS5 log's matching echo
connection ID, `bytes_to_local`, `bytes_to_peer`, `since_last_io` and final
read/write error. A write timeout with `bytes_to_local` increasing faster
than `bytes_to_peer` points toward receiver backpressure. No progress in
either direction with no app-level error points toward the overlay/netstack
path and requires packet or relay diagnostics. A 100 MiB file-manager
download through the manual forward is a separate forwarding comparison.

Keep the test peer and PS5 on the same NetBird policy during comparison.
Record whether the peer path is direct or relayed in the status log. QUIC's
restricted UDP receive buffer and relay behavior are hypotheses, not a
confirmed cause. Do not alter kernel socket limits or weaken ACLs based on
these results alone.
