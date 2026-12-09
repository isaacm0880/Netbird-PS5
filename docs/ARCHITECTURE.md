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
thread scheduling, `GOMAXPROCS=4` and a 120-second watchdog. The updated probe
has now passed six hardware runs on firmware 13.60: all 120 TCP exchanges and
all 162 tests passed, with zero failures. Scheduling
class 3/767 and TLS verification using the installed CA bundle also passed.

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
failed in `golang.zx2c4.com/wireguard/wgctrl`: `os_freebsd.go`
references `wgfreebsd.New`, but that implementation imports C and is removed
when CGO is disabled. The regular FreeBSD kernel configurer brings this package
into the dependency graph even though netstack mode does not use it. The local
`ps5`-tagged replacement described below resolves this compile blocker.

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
are suppressed in netstack mode. The embedded payload's full dependency graph
cross-compiles with `CGO_ENABLED=0`. The first run reached management authentication; engine startup remains unverified.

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


## First embedded client payload (experimental)

`cmd/netbird-ps5` uses `client/embed` with `NoUserspace=false`, which selects
`NB_USE_NETSTACK_MODE=true`. It also sets `NB_DISABLE_NAT_MAPPER=true`, disables
client routes, blocks inbound traffic and LAN access, and does not request a
kernel TUN. `embed.New` initializes the client, and `Start` authenticates with
management and starts the engine. The diagnostic loop reports management and
signal connection flags, assigned overlay IP, discovered and connected peers,
and relay probe results. It only marks the diagnostic session successful when
management and signal are connected and an overlay IP is assigned at its end.
A connected peer is reported only when the upstream peer status says connected.
The session lasts at most 90 seconds after startup; startup is capped at 120
seconds, shutdown at 10 seconds, and the launcher watchdog at 240 seconds.

The application configuration is `/data/netbird/config.json` (mode `0600`).
It is separate from upstream's persisted peer identity
`/data/netbird/peer.json` and state `/data/netbird/state.json`. Upstream checks
for an existing peer identity before using the setup key to register, so later
starts should reconnect as the same peer if those files survive. This behavior
requires confirmation on the console and in the dashboard. After a valid `peer.json` exists, `setup_key` can be empty; the stored private key is passed to `embed.New` and remains unchanged. The setup key is
never printed by our code; output is line-redacted before reaching stdout or
`/data/netbird/netbird-ps5.log`. Upstream and launcher errors appear in
`/data/netbird/launcher.log` when they occur before the Go logger starts.

The CA bundle already verified by the hardware probe is required at
`/data/netbird/ca-certificates.crt`. The payload checks that it contains usable
certificates and sets `SSL_CERT_FILE` before contacting management. A future
standalone release could embed a pinned, regularly refreshed CA bundle with
Go's `embed` package, but that would add certificate provenance and update
responsibilities. The experimental payload uses the separately installed file.

### Pure-Go FreeBSD compatibility patch

`scripts/prepare-wgctrl.sh` creates an ignored local copy of
`golang.zx2c4.com/wireguard/wgctrl` at
`v0.0.0-20241231184526-a9ab2273dd10`. Its upstream `LICENSE.md` is
preserved in the generated local copy.
The local app module replaces this dependency from `toolchain/wgctrl`;
the NetBird submodule is unmodified. The checked-in
`patches/wgctrl-ps5.patch` contains the two-file change. It changes
`os_freebsd.go` to exclude the `ps5` build tag and adds `os_freebsd_ps5.go`
for `freebsd && ps5`.
`wgctrl.New` then returns an explicit unsupported-kernel-WireGuard error.
Ordinary Linux and FreeBSD selection stays unchanged. NetBird's userspace
WireGuard device does not use `wgctrl.New`; this patch permits the dependency
tree to compile with `CGO_ENABLED=0` while failing clearly if a kernel path is
selected. The build script always passes `-tags ps5` and disables CGO.
The app module also repeats NetBird's three upstream `replace` directives for
CIRCL, easyjson and Wails, since Go does not inherit replacements from a
replaced dependency module.

`scripts/prepare-netbird.sh` copies the pinned NetBird submodule into the
ignored `toolchain/netbird` directory and applies `patches/netbird-ps5.patch`.
The patch excludes PS5 from the ordinary FreeBSD information provider and
adds a `ps5` provider. It uses the configured hostname (default `PS5`),
reports PS5 as the environment platform, retains FreeBSD as the OS identifier
and uses Go's actual architecture. It reads firmware from the PS5 SDK
`kernel_get_fw_version()` value passed by the launcher; an unavailable value
remains empty. Missing interfaces return an empty address list. It never runs
`uname` or reads `/etc/os-release`. The ordinary FreeBSD provider is unchanged.
The source patch includes host runnable regression tests with `-tags ps5`.

`launcher/netbird` is an attributed GPL-3.0 adaptation of the pinned PS5
Tailscale launcher. Its upstream license is included. It removes the
Tailscale-specific home icon, notifications and paths, uses
`/data/netbird/launcher.log`, and always selects the verified low scheduling
class. The existing probe launcher and binaries remain untouched.

### Remaining runtime risks

The first client ELF loaded and ran on firmware 13.60. It initialized the
patched Go runtime with class 3/767 scheduling, loaded the configuration and
113 TLS roots, selected userspace WireGuard/netstack, generated `peer.json`,
created WireGuard, authentication and SSH keys, initialized the embedded
client and began management authentication. Then FreeBSD `GetInfo` failed to
run `uname`, found no `/etc/os-release`, and indexed a missing second token
from `uname` output, causing a panic. The PS5-specific provider removes that
operation. The first ELF is backed up as `out/netbird-ps5-first-hardware.elf`;
`out/netbird-probe-m0-working.elf` remains the known-working probe. Panic
traces go to `/data/netbird/launcher.log` through captured stderr; Go startup
stages and failures go to `/data/netbird/netbird-ps5.log`. Both files are on
the console, outside Git.

Cross-compilation proves only that the selected FreeBSD code paths link.
PS5 firmware 13.60 may differ from modern FreeBSD in sockets, interfaces,
signal delivery, timers and filesystem semantics. NetBird's management gRPC,
signal stream, WireGuard UDP, ICE/STUN/TURN and relay flows have not been
verified on the console. Further runs may reveal unsupported syscalls or resource limits. In
particular interface enumeration, route detection in ICE, UDP socket options,
Unix sockets and management/relay transport have not been fully exercised.
Upstream `Client.Status()` runs health probes and may block; the launcher
watchdog is the final bound. The embedded client loaded successfully but may
still exhaust resources during engine startup or peer traffic. Certificate verification depends on
the installed CA bundle. No port forwarding is enabled in this milestone.
The linked ELF is a FreeBSD x86-64 PIE and names only the expected PS5 SPRX
libraries. GNU `readelf` parses its dynamic table; LLVM `llvm-readelf` warns
that the SDK target's `PT_DYNAMIC` span is not a multiple of an ELF dynamic
entry. The probe and first client ELF loaded with this linker arrangement.

### Manual hardware test

1. Keep the console's working CA bundle at
   `/data/netbird/ca-certificates.crt`.
2. Keep the existing `/data/netbird/config.json`, `peer.json` and `state.json`
   for the next test. An existing valid `peer.json` permits an empty setup key.
   Only a first enrollment needs a NetBird setup key. For self-hosting, use
   your HTTPS management URL.
3. Upload it to `/data/netbird/config.json` on the console and set remote mode
   `0600`. The console's FTP port was not supplied; the commands prompt for
   your active FTP service's port. They assume its root exposes `/data` and
   supports `SITE CHMOD`. If it does not, use a console shell/file manager to
   place the file and set the same permissions.
4. Send the ELF to the loader at `192.168.0.212:9021`.
5. Read `/data/netbird/netbird-ps5.log` and
   `/data/netbird/launcher.log`, then check the NetBird dashboard for a peer
   named `PS5` with the reported overlay IP. Repeat the run and confirm the
   same peer identity is reused. A management or signalling flag of `false`,
   missing assigned IP, or absent dashboard peer means registration is not yet
   verified.

For the next test, send only the rebuilt payload from Fish on the development
machine. This command is manual; the build does not send to the console:

```fish
cd ~/Documents/Netbird-PS5
nc -N 192.168.0.212 9021 < out/netbird-ps5.elf
```

For a new console without configuration, use this setup sequence:

```fish
cd ~/Documents/Netbird-PS5
cp cmd/netbird-ps5/config.example.json cmd/netbird-ps5/config.local.json
chmod 600 cmd/netbird-ps5/config.local.json
nano cmd/netbird-ps5/config.local.json
./scripts/build-netbird-ps5.sh
read -P 'PS5 FTP port: ' PS5_FTP_PORT
curl --ftp-create-dirs -T cmd/netbird-ps5/config.local.json "ftp://192.168.0.212:$PS5_FTP_PORT//data/netbird/config.json"
curl -Q 'SITE CHMOD 700 /data/netbird' -Q 'SITE CHMOD 600 /data/netbird/config.json' "ftp://192.168.0.212:$PS5_FTP_PORT/"
nc -N 192.168.0.212 9021 < out/netbird-ps5.elf
curl "ftp://192.168.0.212:$PS5_FTP_PORT//data/netbird/netbird-ps5.log" -o out/netbird-ps5-console.log
curl "ftp://192.168.0.212:$PS5_FTP_PORT//data/netbird/launcher.log" -o out/netbird-launcher-console.log
```

The CA bundle is already installed on this console. If it is removed, restore
the previously working `ca-certificates.crt` to `/data/netbird/` before the
test. On a second run, leave `peer.json` and `state.json` in place and compare
the dashboard peer identity and assigned IP; this tests persistence.
