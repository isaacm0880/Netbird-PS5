#!/usr/bin/env python3
"""Manually test full-duplex NetBird TCP echo with bounded memory and hashes."""

import argparse
import hashlib
import socket
import sys
import threading
import time


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("host", help="PS5 NetBird IP")
    parser.add_argument("port", type=int)
    parser.add_argument("--mib", type=int, default=100)
    parser.add_argument("--timeout", type=float, default=60, help="per-operation timeout in seconds")
    parser.add_argument("--read-delay", type=float, default=0, help="pause between reads to simulate a slow receiver")
    args = parser.parse_args()
    if not 1 <= args.mib <= 1024 or args.timeout <= 0 or args.read_delay < 0:
        parser.error("mib must be 1..1024, timeout positive, and read-delay nonnegative")

    expected = args.mib << 20
    block = bytes(range(256)) * 256
    sent_hash = hashlib.sha256()
    received_hash = hashlib.sha256()
    received = 0
    read_error = None
    started = time.monotonic()

    with socket.create_connection((args.host, args.port), timeout=args.timeout) as conn:
        conn.settimeout(args.timeout)

        def reader():
            nonlocal received, read_error
            try:
                while chunk := conn.recv(65536):
                    received_hash.update(chunk)
                    received += len(chunk)
                    if received // (10 << 20) > (received - len(chunk)) // (10 << 20):
                        print(f"received={received} elapsed={time.monotonic() - started:.1f}s", flush=True)
                    if args.read_delay:
                        time.sleep(args.read_delay)
            except OSError as exc:
                read_error = exc

        worker = threading.Thread(target=reader, daemon=True)
        worker.start()
        sent = 0
        try:
            while sent < expected:
                chunk = block[: min(len(block), expected - sent)]
                conn.sendall(chunk)
                sent_hash.update(chunk)
                sent += len(chunk)
                if sent % (10 << 20) == 0:
                    print(f"sent={sent} elapsed={time.monotonic() - started:.1f}s", flush=True)
            conn.shutdown(socket.SHUT_WR)
            worker.join(args.timeout + 5)
        except (OSError, KeyboardInterrupt) as exc:
            print(f"send stopped after {sent} bytes: {exc}", file=sys.stderr)
            return 2
        if worker.is_alive():
            print("receive did not finish before timeout", file=sys.stderr)
            return 2

    elapsed = time.monotonic() - started
    print(f"sent={sent}/{expected} received={received}/{expected} elapsed={elapsed:.2f}s")
    print(f"sent_sha256={sent_hash.hexdigest()} received_sha256={received_hash.hexdigest()}")
    if read_error or received != expected or sent_hash.digest() != received_hash.digest():
        print(f"transfer failed: read_error={read_error}", file=sys.stderr)
        return 1
    print("transfer integrity verified")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
