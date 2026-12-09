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

## Current probe and next hardware gate

The first M0 Go payload ran on firmware 13.60. Network tests passed except the
original TCP loopback test, which succeeded twice and returned EOF three times
in five runs. That test ignored server-side errors and closed immediately after
writing, so the evidence does not yet distinguish a test race from a PS5 socket
or runtime fault. The updated probe uses 20 separate loopback listeners with a
bounded PING/PONG/ACK exchange. It reports both endpoints' errors, per-iteration
outcomes and an aggregate failure status. The launcher retains low-priority
thread scheduling, `GOMAXPROCS=4` and a 120-second watchdog. The new ELF must
be run on hardware before interpreting the result.

Build with `./scripts/build-probe.sh`. The output is `out/netbird-probe.elf`;
the known-working M0 copy at `out/netbird-probe-m0-working.elf` is untouched.
The SDK, patched Go toolchain, cached dependencies and generated binaries stay
local and are excluded from Git.

## NetBird source inspection and integration plan

`upstream/netbird` pins the upstream source. Its current `go.mod` requires Go
1.26.0 and requests toolchain 1.26.10; the installed patched Go 1.27.1 should
meet the language requirement, but dependency compilation and runtime behavior
must be validated separately. NetBird's root license is BSD-3-Clause except
`management/`, `signal/`, `relay/` and `combined/`, which are AGPLv3. The PS5
Tailscale launcher submodule is GPL-3.0. Keep submodules and attribution intact
and review distribution obligations before releasing a combined binary.

An initial `GOOS=freebsd GOARCH=amd64 CGO_ENABLED=0` compile of `client/link`
currently fails in `golang.zx2c4.com/wireguard/wgctrl`: `os_freebsd.go`
references `wgfreebsd.New`, but that implementation imports C and is removed
when CGO is disabled. The regular FreeBSD kernel configurer brings this package
into the dependency graph even though netstack mode would not use it. The next
implementation step needs a narrowly scoped, licensed upstream patch or local
module replacement that excludes the unused kernel path for pure-Go FreeBSD.
Do not enable CGO merely to make this dependency compile on PS5.

`client/link` is a useful reference: it constructs `client/embed`, supplies
identity/state paths, blocks inbound access, disables NAT mapping by default,
and forwards **outbound HTTP only**. Its interactive browser login is unsuitable
for a headless console. The embedded API is more appropriate for our payload:
`embed.New` sets `NB_USE_NETSTACK_MODE=true` and skips the local SOCKS proxy;
`Start` connects to management and signaling; `Status` exposes connection
state; and `Dial`, `ListenTCP`, `ListenUDP` use the userspace netstack. The
FreeBSD `iface_new.go` path selects `NewNetstackDevice` with this mode, so no
kernel TUN or `ifconfig` setup is expected on that path. The ordinary FreeBSD
interface path does use `ifconfig` and a TUN and must stay unused. Netstack mode
also avoids host route configuration; embedded options disable server routes,
and `DisableClientRoutes` can be set for the initial payload. System DNS changes
are suppressed in netstack mode. `CGO_ENABLED=0` is the target build setting,
but the full dependency graph still needs a successful cross-compile.

NetBird still needs working TLS roots and DNS to reach management, signaling
and relays. Peer links use userspace WireGuard plus ICE/STUN/TURN and UDP where
available; relay connectivity must be checked where direct NAT traversal fails.
The existing probe confirms basic DNS, HTTPS and UDP on this console, not these
higher-level flows. The PS5's FreeBSD-derived syscall layer may differ from the
modern FreeBSD ABI expected by dependencies; process signals, sockets, file
permissions, interface discovery, DNS and timer behavior need on-console checks.
Disable NAT port mapping (`NB_DISABLE_NAT_MAPPER=true`) initially to avoid
router changes. Runtime state and credentials belong under `/data/netbird` with
restricted permissions, outside Git and outside payload logs.

The first functional payload should use `client/embed` directly with a bounded
startup, graceful shutdown and status logging. Start with a host prototype,
then a PS5 build that reads a setup key from a local file, persists config and
state under `/data/netbird`, connects to management/signaling and reports peer
and relay status. Keep `BlockInbound=true` initially and test authenticated
outbound `Dial` to one authorized peer. Once that is proven on hardware,
introduce `ListenTCP` on one explicitly allowed overlay port and relay it to
one fixed localhost service. Disable `BlockInbound` only for that milestone,
apply NetBird policy, validate local destination restrictions and cleanly close
both sides. `ListenUDP` can support a later Remote Play flow, with per-flow
limits and timeouts. FTP may require multiple passive data ports. Do not enable
system-wide routes, host TUN, generic proxying or unauthenticated listeners.
