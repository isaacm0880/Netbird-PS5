# Architecture and testing plan

## Scope

The intended design is a process-local NetBird overlay adapter, rather than a kernel-level VPN:

```text
Authorized NetBird peer
       |  encrypted overlay
NetBird management/signaling + WireGuard userspace
       |
PS5 ELF process (patched Go runtime)
       |-- explicitly allowed inbound TCP/UDP relays --> 127.0.0.1:PS5-service
       |-- selected outbound local forwards ---------> permitted NetBird peer
       |-- local status API / logs
```

The console's native networking stack and its default routes remain unchanged. Inbound TCP/UDP are separate workstreams; do not assume nblink provides either inbound transport or generic UDP forwarding.

## M0: minimal payload acceptance

Before introducing NetBird:

1. Pin a known PS5 payload SDK and the patched Go toolchain, documenting exact revisions.
2. Review the reference C ELF launcher and required syscalls; adapt under applicable upstream licenses.
3. Start Go with known safe scheduling, bounded CPU/thread use and a watchdog in experimental builds.
4. Log build ID, firmware/kernel details, Go initialization, socket capability tests and clean shutdown to `/data/netbird/`.
5. Confirm that repeat launches do not leave old processes behind and that the payload exits without hanging the console.

**Acceptance:** a PS5 ELF is built reproducibly, launched on real PS5 hardware, produces intelligible logs and stops cleanly.

## M1: userspace NetBird acceptance

1. Build an ordinary non-PS5 userspace prototype first using upstream NetBird dependencies.
2. Pin versions; inspect build tags, cgo and OS-specific code before compiling for freebsd/amd64.
3. Add NetBird initialization incrementally, preserving the M0 test path.
4. Test DNS, certificate trust, signaling, STUN/ICE, reconnect and encrypted peer connectivity.
5. Verify that no system routes or DNS settings are unexpectedly modified.

**Acceptance:** the console appears as an authorized NetBird peer, connects through the overlay and recovers after an ordinary reconnection.

## M2/M3: secure service forwarding

- Require explicit destination port allowlists; default deny.
- Honor NetBird-side policies before accepting connections.
- Verify peer identity on each inbound session where the NetBird API makes this available; do not trust arbitrary localhost headers.
- Test TCP FTP and payload-loader connections separately; FTP may require additional passive-data ports.
- For UDP, associate traffic by authenticated peer and flow with idle expiry, and limit resource use.
- Protect any management/status interface with authentication; never expose a key in a URL or log.

## PS5-specific risks

- Go runtime signal context and syscall number emulation.
- No TUN device, missing OS DNS/certificate files and Sony-specific network errors.
- FIFO scheduling and CPU starvation; do not test spinning goroutines at the default priority.
- Suspend/resume and Wi-Fi/Ethernet transitions.
- Single daemon instance and safe restart/update behavior.

## References and licensing

The reference project's PS5-specific patches and launcher are GPL-3.0 and may be reused only with proper license compliance. NetBird dependencies have their own licenses; verify the complete dependency/license set before copying code or distributing binaries. The design documents do not incorporate copied source code.
