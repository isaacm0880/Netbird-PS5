#!/usr/bin/env python3
"""Manually send an ELF and separate TCP upload time from payload output time."""

import argparse
import socket
import sys
import time


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("elf")
    parser.add_argument("host")
    parser.add_argument("port", type=int)
    parser.add_argument("--timeout", type=float, default=180)
    args = parser.parse_args()

    started = time.monotonic()
    with socket.create_connection((args.host, args.port), timeout=10) as sender:
        connected = time.monotonic()
        sender.settimeout(args.timeout)
        sent = 0
        with open(args.elf, "rb") as payload:
            while chunk := payload.read(1024 * 1024):
                sender.sendall(chunk)
                sent += len(chunk)
        uploaded = time.monotonic()
        sender.shutdown(socket.SHUT_WR)
        print(
            f"TCP connected in {connected - started:.3f}s; "
            f"sent {sent} bytes in {uploaded - connected:.3f}s "
            "(client sendall, including network backpressure)",
            flush=True,
        )
        first = None
        try:
            while chunk := sender.recv(65536):
                if first is None:
                    first = time.monotonic()
                    print(f"First payload output {first - uploaded:.3f}s after sendall", flush=True)
                sys.stdout.buffer.write(chunk)
                sys.stdout.buffer.flush()
        except socket.timeout:
            print(f"No sender EOF within {args.timeout:g}s after upload", file=sys.stderr)
            return 2
        finished = time.monotonic()
        print(f"Sender EOF {finished - uploaded:.3f}s after sendall", flush=True)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
