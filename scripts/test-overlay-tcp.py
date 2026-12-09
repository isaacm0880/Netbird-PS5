#!/usr/bin/env python3
"""Measure full-duplex NetBird TCP echo, including deliberately slow reads."""

import argparse
import hashlib
import selectors
import socket
import sys
import time

BLOCK = bytes(range(256)) * 256
REPORT_BYTES = 10 << 20


def transfer(host, port, expected, idle_timeout, total_timeout, read_delay):
    sent_hash = hashlib.sha256()
    received_hash = hashlib.sha256()
    sent = received = reads = writes = 0
    started = last_progress = last_report = time.monotonic()
    next_sent_report = next_received_report = REPORT_BYTES
    next_read = started
    write_closed = False
    eof = False
    with socket.create_connection((host, port), timeout=idle_timeout) as conn:
        conn.setblocking(False)
        with selectors.DefaultSelector() as selector:
            while not eof:
                now = time.monotonic()
                if now - last_progress >= idle_timeout:
                    raise TimeoutError(f"no send or receive progress for {idle_timeout}s; sent={sent} received={received} reads={reads} writes={writes}")
                if total_timeout and now - started >= total_timeout:
                    raise TimeoutError(f"total transfer exceeded {total_timeout}s; sent={sent} received={received} reads={reads} writes={writes}")
                events = 0
                if now >= next_read:
                    events |= selectors.EVENT_READ
                if sent < expected:
                    events |= selectors.EVENT_WRITE
                if not events:
                    time.sleep(min(0.5, next_read - now))
                    continue
                selector.register(conn, events)
                wait = min(0.5, max(0.0, idle_timeout - (now - last_progress)))
                if next_read > now:
                    wait = min(wait, next_read - now)
                ready = selector.select(wait)
                selector.unregister(conn)
                for _, mask in ready:
                    if mask & selectors.EVENT_READ and time.monotonic() >= next_read:
                        try:
                            chunk = conn.recv(65536)
                        except BlockingIOError:
                            continue
                        except OSError as exc:
                            raise OSError(f"recv failed after sent={sent} received={received}: {exc}") from exc
                        if not chunk:
                            eof = True
                        else:
                            received_hash.update(chunk)
                            received += len(chunk)
                            reads += 1
                            last_progress = time.monotonic()
                            next_read = last_progress + read_delay
                    if mask & selectors.EVENT_WRITE and sent < expected:
                        chunk = BLOCK[: min(len(BLOCK), expected - sent)]
                        try:
                            n = conn.send(chunk)
                        except BlockingIOError:
                            continue
                        except OSError as exc:
                            raise OSError(f"send failed after sent={sent} received={received}: {exc}") from exc
                        if n:
                            sent_hash.update(chunk[:n])
                            sent += n
                            writes += 1
                            last_progress = time.monotonic()
                if sent == expected and not write_closed:
                    conn.shutdown(socket.SHUT_WR)
                    write_closed = True
                now = time.monotonic()
                if now - last_report >= 10 or sent >= next_sent_report or received >= next_received_report:
                    print(f"sent={sent} received={received} reads={reads} writes={writes} elapsed={now-started:.1f}s", flush=True)
                    last_report = now
                    while sent >= next_sent_report:
                        next_sent_report += REPORT_BYTES
                    while received >= next_received_report:
                        next_received_report += REPORT_BYTES
    elapsed = time.monotonic() - started
    print(f"sent={sent}/{expected} received={received}/{expected} elapsed={elapsed:.2f}s reads={reads} writes={writes}")
    print(f"sent_sha256={sent_hash.hexdigest()} received_sha256={received_hash.hexdigest()}")
    if sent != expected or received != expected or sent_hash.digest() != received_hash.digest():
        raise ValueError("echo truncated or SHA-256 mismatch")
    print("transfer integrity verified")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("host", help="PS5 NetBird IP")
    parser.add_argument("port", type=int)
    parser.add_argument("--mib", type=int, default=100)
    parser.add_argument("--timeout", type=float, default=60, help="seconds without any transfer progress")
    parser.add_argument("--total-timeout", type=float, default=300, help="whole-transfer cap; 0 disables it")
    parser.add_argument("--read-delay", type=float, default=0, help="seconds after each recv call; small recv sizes can make this much slower than expected")
    args = parser.parse_args()
    if not 1 <= args.mib <= 1024 or args.timeout <= 0 or args.total_timeout < 0 or args.read_delay < 0:
        parser.error("mib must be 1..1024; timeouts and read delay must be nonnegative")
    try:
        transfer(args.host, args.port, args.mib << 20, args.timeout, args.total_timeout, args.read_delay)
    except (OSError, TimeoutError, ValueError, KeyboardInterrupt) as exc:
        print(f"transfer stopped: {exc}", file=sys.stderr)
        return 1
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
