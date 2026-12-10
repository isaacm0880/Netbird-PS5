# Architecture and testing plan

## Scope

The intended design is a process-local NetBird overlay adapter, rather than a kernel-level VPN:

```text
Authorized NetBird peer
       |  encrypted overlay
NetBird management/signaling + WireGuard userspace
       |
PS5 ELF process (patched Go runtime)
       |-- explicit or catch-all TCP/UDP forwarding --> local PS5 service
       |-- selected outbound local forwards ---------> permitted NetBird peer
       |-- authenticated native HTTPS LAN and overlay dashboards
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
cross-compiles with `CGO_ENABLED=0`. Subsequent hardware runs verified engine
startup, authentication, direct peers and WireGuard handshakes.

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


## Hardware status and current design

On firmware 13.60, the patched Go 1.27.1 runtime and PS5 Payload SDK v0.43
loaded the 38 MB NetBird ELF with scheduling class 3/767. The probe passed
120/120 TCP round trips and 162/162 total tests. The client loaded 113 TLS
subjects, registered and authenticated with NetBird Cloud, connected to
management, signalling and WebSocket relays, discovered peers, established
direct connections and WireGuard handshakes, completed 60-second diagnostic
sessions, and shut down at the application level. The same peer identity and
assigned NetBird IP survived relaunches. The peer appeared in the dashboard.
Later hardware tests verified inbound and outbound TCP application bytes.

Hardware testing of `8e4384b` additionally confirmed persistent service
startup, stable peer identity and assigned IP, correct dashboard online/offline
status, WireGuard peer connections, resource diagnostics, duplicate-instance
rejection (`NetBird is already running (PID: 386)`), Payload Manager
termination, SIGTERM cancellation of reconnect loops, clean exit code 0 and
native lock release. The Linux `nc -N` sender stayed open after service
detachment and even after termination. This was resolved and measured on the
following `55c1d10` hardware test.

Hardware testing of `55c1d10` confirmed sender EOF while NetBird remained
online, duplicate sender exit, Payload Manager termination/relaunch and peer
identity/IP reuse. The 39,066,424-byte ELF took 14.771 seconds to upload;
first terminal output arrived 0.606 seconds later. Go image copy and
relocation took 18 ms, and the service was active 1.572 seconds after native
entry. Sender EOF arrived 2.176 seconds after upload. Network transfer
dominates startup; no further runtime startup optimization is planned. The
hardware-working ELF is preserved as
`out/netbird-ps5-sender-eof-hardware-working.elf`.

The current hardware build also connected through Payload Manager directly,
showed connected, duplicate and intentional shutdown notifications, forwarded
web file manager uploads/downloads on TCP 8888 and the Payload Manager web
interface on TCP 8084, worked from outside the local LAN, recovered after a
PS5 network interruption and coexisted with NanoDNS. A 10 MiB bidirectional
echo had matching SHA-256 hashes in 4.17 s; a subsequent 100 MiB test stalled
after returning 3,584,640 correct bytes before timing out. See
[sustained transfer diagnostics](TRANSFER_DIAGNOSTICS.md). The tested ELF is
preserved as `out/netbird-ps5-traffic-hardware-working.elf`.

Hardware validation of `dff30f2` confirmed startup, connection-loss and
reconnection notifications, automatic network recovery, continued access to
the existing web interfaces, and live addition of a TCP forwarding listener.
The 10 MiB echo completed in 1.66 seconds and the 100 MiB echo in 14.41
seconds with matching SHA-256 hashes. A 100 MiB slow-receiver variant stalled
after sending 6,815,744 bytes; the PS5 echo write timed out after two minutes
and cleaned up. See [transfer diagnostics](TRANSFER_DIAGNOSTICS.md). The ELF is
backed up locally as `out/netbird-ps5-dff30f2-hardware-working.elf`.

The first client ELF crashed while FreeBSD `GetInfo` tried to run `uname` and
indexed an absent version token; `/etc/os-release` was also absent. The
reproducible `patches/netbird-ps5.patch` excludes PS5 from that provider and
uses a PS5-specific implementation. It reports the configured hostname,
`PS5` environment platform, underlying `FreeBSD` OS and actual Go architecture.
Firmware comes from the PS5 SDK's `kernel_get_fw_version()` through the
launcher. Missing firmware or interface information cannot cause that panic.
The normal FreeBSD provider is unchanged.

`client/embed` selects userspace WireGuard/netstack. No TUN, kernel WireGuard,
host route or system DNS manager is selected. NanoDNS remains responsible for
host DNS, and NetBird does not bind host port 53. Management, signalling,
relay, STUN and TURN names still use ordinary Go/PS5 DNS resolution. NetBird's
userspace firewall enforces management ACLs on overlay traffic. The embedded
SSH server is explicitly disabled; a local managed policy that insists on
enabling it makes startup fail. The only host connections made by a configured
forward are to its validated local destination.

The application configuration is `/data/netbird/config.json` with mode `0600`.
The existing `/data/netbird/peer.json` and `/data/netbird/state.json` stay in
place. A setup key is needed only for first registration; a valid stored
private key allows `setup_key` to be empty. Setup keys are redacted from
application logs. Never upload or commit a peer identity or state file to the
source repository.

The known-working probe, first client ELF and latest hardware-validated client
ELF are preserved locally as `out/netbird-probe-m0-working.elf`,
`out/netbird-ps5-first-hardware.elf` and
`out/netbird-ps5-hardware-working.elf`. The persistent service validated from
`8e4384b` is `out/netbird-ps5-service-hardware-working.elf`. The new
`out/netbird-ps5.elf` has not
been tested on PS5 hardware.

### Single-instance protection

The native launcher acquires `/data/netbird/netbird.lock` before mapping the
large Go image or reading mutable peer state. It calls FreeBSD amd64 syscall
131 (`flock`) with `LOCK_EX|LOCK_NB`, as identified in the pinned Go syscall
table, and checks a second independent open of that same file is rejected on
the actual filesystem. If the syscall or filesystem does not enforce the lock,
the payload fails closed. A duplicate exits without signalling or changing the
owner, and prints the owner's PID when it has been recorded. The PID is only
informational; the advisory lock controls exclusion. The lock file is never
unlinked, so process termination and reboot release the kernel lock without
creating a stale-file race. The descriptor has `FD_CLOEXEC`, remains open
across the direct Go image jump, and closes at process exit. Go checks that
the native lock descriptor still exists before loading configuration. Host
tests cover simultaneous launches, duplicate rejection, normal release and
stale PID recovery. PS5 testing of `8e4384b` confirmed duplicate rejection
and lock release after termination. Older backup ELFs predate the lock;
do not launch one alongside this service.

The launcher sets its process name to `netbird-ps5.elf`. Hardware testing of
`8e4384b` confirmed Payload Manager termination, SIGTERM cancellation of
reconnect loops, clean exit code 0 and lock release. The watchdog cannot
relaunch: it only disarms or sends SIGKILL to its own PID on expiry.
SIGINT and SIGTERM request graceful shutdown. A forced termination closes the
process lock via the kernel.

### Service lifecycle and diagnostics

Omitting `mode` retains the existing bounded `diagnostic` session. Explicit
`"mode":"service"` runs until signalled or terminated. The launcher saves the
sender on a dedicated descriptor while redirecting Go stdout and stderr to
the launcher log. Service mode shuts down the sender socket write side and
closes the saved sender only after the embedded client and listeners start
successfully. Write-side shutdown is needed because another descriptor in
the loader may still refer to the socket; plain close left Linux `nc -N`
waiting even after service termination on `8e4384b`. The shutdown path was
confirmed on PS5 with `55c1d10`. Closing fd 0 on that build returned EPERM;
the updated build leaves loader-owned stdin untouched because write-side
socket shutdown already delivers EOF. The launcher logs fd identities to distinguish
stdio, sender, lock and watchdog descriptors;
application and upstream logs continue in a rotating file. The launcher
captures Go stderr and panic traces in `/data/netbird/launcher.log`. Its
240-second native watchdog now protects only initial startup: Go disarms it
after the first bounded client startup attempt. Thus a healthy service is not
killed after four minutes. Failed service starts retry with bounded exponential
backoff; permission and invalid-credential errors stop. NetBird's own engine
already retries interrupted management sessions with a 1-to-15-second backoff.
The service watches management and signal status and restarts the embedded
client after a configurable sustained disconnection. A failed stop aborts the
restart to avoid two engines sharing one identity. The ordinary FreeBSD network
monitor is disabled in netstack mode; Wi-Fi/Ethernet interruption recovery
therefore still needs hardware testing.

Every `resource_interval`, logs include PID, process uptime, Go heap allocation
and reserved Go heap memory, goroutine count, connected peer count, connection
and restart counts, and per-forward active connections, rejects and bytes.
**Go heap metrics are not total process RSS.** A reliable PS5 file-descriptor
count is not yet available, so none is reported. The application log rotates
at `log_max_bytes` and retains `log_backups` files. The launcher log is
truncated when it exceeds 1 MiB during a running service; its most recent
panic trace can be lost after that truncation, so retrieve crash logs soon.
The fixed scheduling class 3/767 and GOMAXPROCS=4 remain in effect.

### Sender timing and notifications

The native launcher records a monotonic start time before setup and passes it
to Go. Launcher, image copy/relocation and Go startup checkpoints report
elapsed milliseconds. The first native line occurs only after the ELF loader
has accepted and started the payload, so its absence during upload cannot be
attributed to Go or NetBird. Use `scripts/measure-elf-send.py` to measure TCP
`sendall` separately from the gap to first output and sender EOF. `sendall`
includes TCP backpressure but does not prove the loader has finished mapping
the ELF. Compare the script's intervals with launcher and Go stage times to
locate the delay. The build already uses `-s -w -trimpath`; the embedded Go
binary dominates the 38 MB ELF. No compression or unverified loader changes
are used.

`notifications` defaults to `true`; set it to `false` to suppress native and
Go pop-ups. The native launcher uses the PS5 SDK notification request for
duplicate launches and early native failures. The pure-Go client writes the
same request layout to `/dev/notification0` for confirmed connection, Go
startup failure and intentional service shutdown. Connected is shown once per
service lifetime after management is connected and a valid
assigned NetBird IP is available. Automatic reconnects do not repeat it.
After acquiring the native lock, the launcher also shows `NetBird —
Starting...` before mapping Go. A duplicate exits before this point and keeps
its duplicate notification. Once management and signalling have both been
seen connected, a continuous outage of `notification_loss_after` (default
20 seconds) shows a single connection-lost notification. Restoration shows
one reconnected notification. Short interruptions and the initial login are
silent. Intentional shutdown cancels the monitor and does not generate a
connection-lost notification. The notice state survives an embedded-client
restart so retries do not repeat the loss notification. This implements
[issue #2](https://github.com/isaacm0880/Netbird-PS5/issues/2), including
its later network-loss comment. Payload Manager delays before native entry
cannot be covered by the payload.
Notification errors are logged and ignored. The request layout follows the
local upstream PS5 Tailscale implementation and retains its attribution.
These pop-ups have not yet been tested on PS5 hardware.

The connected notification in `55c1d10` did not appear and neither log
recorded an attempt. NetBird records its assigned address with a CIDR suffix,
while the notification code used `netip.ParseAddr`, which rejects CIDR. The
updated code also accepts `netip.ParsePrefix`, uses its host address in the
pop-up, and logs enablement, status eligibility, attempts and API results.
The management status may become available after sender detachment; the
service checks it on subsequent monitor ticks. A standalone native probe
can distinguish SDK API behavior from the pure-Go `/dev/notification0` path
on firmware 13.60.

If the next build logs a connected notification attempt but the PS5 still
shows no pop-up, build and manually send the separate probe. It does not
initialize NetBird, touch peer state, or acquire the NetBird lock:

```fish
bash scripts/build-notification-probe.sh
nc -N REPLACE_WITH_CONSOLE_LAN_IP 9021 < out/netbird-notification-probe.elf
```

The probe prints the SDK `sceKernelSendNotificationRequest` return code and
errno, then the `/dev/notification0` open/write results. It requests two
short pop-ups so the SDK and device paths can be compared independently.
An API success code or full write confirms submission, not necessarily UI
display; record both the terminal result and what appeared on screen.

### 2026-12-09 service startup regression

The hardware-validated `103be18` client connected using an existing identity.
The `d4fdfc3`/`4b5d2e3` service build acquired its lock twice in two separate
launches, mapped Go, then printed only `netbird-ps5: failed`; neither launch
added an application log line or appeared online. The generic message came
from `cmd/netbird-ps5/main.go:main` after `run` returned an error. That error
path discarded the cause. New operations before the first application log
included rotating log open, permission change, and immediate sender detachment
through `/dev/null` and `dup2`. Hardware evidence cannot identify which
failed. The first launch may have exited before the second acquired its lock
69 seconds later. Each launch passed an independent-open lock check, so this
does not by itself show broken PS5 `flock`.

The diagnostic build writes PID-tagged checkpoints to the sender and native
launcher log before and after data directory, lock descriptor check,
configuration, log open, logging setup, TLS, embedded client setup, signal
setup, and NetBird start. Failures include the actual error and numeric errno
when available. It no longer needs `/dev/null` to detach; it also avoids
changing permissions on an already open application log and rejects unsafe
existing permissions. `8e4384b` then started successfully on hardware, but
the earlier failing operation was not isolated. SIGINT/SIGTERM are logged and
cancel reconnect loops.
The launcher duplicates a sender socket from stdout, stderr or stdin (preferring
stdout when it is a socket), then uses `dup2` on descriptors 1 and 2; Go
shuts down and closes only the saved sender descriptor and closes stdin after
startup.
The lock descriptor is never passed to `dup2` or closed during detachment.
SIGKILL cannot be caught. Native `goload_enter` jumps to Go without returning,
and patched Go `runtime.exit` uses process-wide `SYS_exit`; a normal Go exit
ends the native watchdog thread and releases the lock. Hardware testing of
`8e4384b` confirmed that lifecycle through Payload Manager termination.

### TCP forwarding and application tests

[Automatic same-port forwarding feasibility](AUTOMATIC_FORWARDING.md) is
documented separately. [Forwarding configuration reload](CONFIG_RELOAD.md)
describes the live listener transaction and restart-required settings.
The pinned embed/netstack API requires exact-port
listeners; no automatic catch-all mode is implemented.

A configured `tcp_forwards` entry opens a `client/embed.ListenTCP` listener on
the NetBird netstack address. It does not open a listener on the physical LAN.
The local destination must be loopback or an exact private IP currently
assigned to the console; hostnames and arbitrary LAN destinations are rejected.
NetBird's userspace firewall and ACL manager remain enabled. The client only
sets `BlockInbound=false` when a forward or echo listener is configured. Each
connection has a bounded dial timeout and idle deadlines in both directions,
uses TCP half-close when the connection supports it, and counts transferred
bytes. Global and per-listener limits reject excess connections. Listener and
connection cleanup precede client shutdown or restart. An unavailable local
service closes only that connection and is logged.

The optional echo listener runs on the overlay and uses the same ACL path,
limits and idle timeout. The optional outbound test uses only `embed.Dial` and
requires the destination IP to be a discovered NetBird peer. It sends random
bytes to an echo server and compares the response byte for byte. A WireGuard
handshake alone never counts as successful application traffic. The outbound
test is limited to 1 MiB per attempt and runs at its configured interval.

FTP control forwarding alone does not transfer passive-mode data. Set the FTP
server to a narrow passive port range and add one explicit forward per passive
port, with NetBird ACLs covering those ports. The FTP server may advertise its
LAN address in PASV; clients may need EPSV or a server setting that advertises
the NetBird address. Validate this separately before claiming FTP support.

### Configuration reference

The [example](../cmd/netbird-ps5/config.example.json) includes all options.
Existing configurations keep diagnostic mode and have no listeners.

| Option | Default | Meaning |
| --- | --- | --- |
| `management_url`, `setup_key`, `hostname`, `log_level` | existing values; hostname `PS5` | Existing enrollment and logging options. |
| `mode` | `diagnostic` | `diagnostic` or `service`. |
| `notifications` | `true` | Best-effort PS5 connection, duplicate, startup failure and intentional shutdown pop-ups. |
| `notification_loss_after` | `20s` | Sustained management/signalling outage before one loss notification; 10s–10m. |
| `startup_timeout`, `diagnostic_duration` | `90s`, `60s` | Startup cap (at most 120s) and diagnostic session cap (at most 90s). |
| `tcp_forwards` | `[]` | Up to 16 `{name,netbird_port,local_address,max_connections,idle_timeout}` entries; per-rule idle timeout defaults to the global value. |
| `udp_forwards` | `[]` | Up to 16 `{name,netbird_port,local_address,max_sessions,idle_timeout}` datagram rules; disabled by default. |
| `global_udp_session_limit` | `64` | Maximum simultaneous source-address UDP sessions across all rules (1–256). |
| `web` | disabled | `{enabled,port}` overlay-only status and configuration page; port defaults to 19080 when enabled. |
| `echo` | disabled | `{enabled,port,max_connections}` overlay echo listener. |
| `outbound_test` | disabled | `{enabled,address,bytes,interval}`; address is a NetBird peer IP and TCP port. |
| `global_connection_limit` | `32` | Maximum simultaneous inbound forward/echo connections (1–256). |
| `connect_timeout`, `idle_timeout` | `5s`, `2m` | Local dial and idle connection deadlines. |
| `reconnect_initial`, `reconnect_max` | `1s`, `30s` | Service retry backoff bounds. |
| `reconnect_after` | `2m` | Sustained management/signal outage before client restart. |
| `resource_interval` | `30s` | Lightweight service resource log interval. |
| `log_max_bytes`, `log_backups` | `1048576`, `3` | Application log size and retained rotated files. |

A loopback web forward can be added explicitly as:

```json
{"name":"web","netbird_port":18888,"local_address":"127.0.0.1:8888","max_connections":4}
```

Add it to `tcp_forwards`; a service bound only to the console's LAN address
requires that exact assigned private address as `local_address`. Do not add a
forward to another LAN host. For traffic verification, use `"echo":
{"enabled":true,"port":19001,"max_connections":2}` and arrange a NetBird
policy that permits only the intended test peer to TCP port 19001. Keep these
entries absent or disabled when testing the baseline service.

### Manual validation plan

Use an ignored local config, transfer it to `/data/netbird/config.json` with
mode `0600`, and leave `peer.json` and `state.json` untouched. The repository
build does not send anything to the console. Substitute the console's LAN IP,
FTP port and dashboard-reported NetBird IP; never commit those values.

From Fish on the development machine:

```fish
cd ~/Documents/Netbird-PS5
./scripts/build-netbird-ps5.sh
set -l PS5_LAN_IP 'REPLACE_WITH_CONSOLE_LAN_IP'
set -l FTP_PORT 'REPLACE_WITH_CONSOLE_FTP_PORT'
curl "ftp://$PS5_LAN_IP:$FTP_PORT//data/netbird/config.json" -o cmd/netbird-ps5/config.local.json
chmod 600 cmd/netbird-ps5/config.local.json
nano cmd/netbird-ps5/config.local.json
curl --ftp-create-dirs -T cmd/netbird-ps5/config.local.json "ftp://$PS5_LAN_IP:$FTP_PORT//data/netbird/config.json"
curl -Q 'SITE CHMOD 600 /data/netbird/config.json' "ftp://$PS5_LAN_IP:$FTP_PORT/"
nc -N $PS5_LAN_IP 9021 < out/netbird-ps5.elf
```

Before forwarding tests, validate this diagnostic build with the existing
`"mode":"service"` configuration and no forwarding rules. On CachyOS Fish,
use the console's FTP service port for log retrieval (do not upload a fresh
configuration or identity):

```fish
set -l PS5_LAN_IP 192.168.0.212
set -l FTP_PORT REPLACE_WITH_CONSOLE_FTP_PORT
python3 scripts/measure-elf-send.py out/netbird-ps5.elf $PS5_LAN_IP 9021
curl --fail "ftp://$PS5_LAN_IP:$FTP_PORT//data/netbird/launcher.log" -o /tmp/netbird-launcher.log
curl --fail "ftp://$PS5_LAN_IP:$FTP_PORT//data/netbird/netbird-ps5.log" -o /tmp/netbird-app.log
tail -n 80 /tmp/netbird-launcher.log
tail -n 80 /tmp/netbird-app.log
```

The script prints TCP connect time, time spent writing the ELF to the socket,
time from completed write to first payload output, and time until sender EOF.
Compare with `stage=native_entry`, `goload: stage=copy_relocate`, `goload:
stage=go_entry`, and Go `elapsed_ms` lines. The sender should receive EOF soon
after `stage=service_active complete` while the service remains online. If it
does not, capture `fd_identity` and `sender detach` lines and check whether
`shutdown fd` failed. Then check that a second launch shows the duplicate
notification, that a connected pop-up contains the assigned NetBird IP, and
that intentional Payload Manager termination shows `NetBird disconnected`.
Set `"notifications":false` in `config.json` to test suppression; existing
configurations default to enabled. Restore the original config after testing.

First confirm `stage=service_active complete` and a fresh app log entry. Then
send the ELF a second time while the first PID remains active: the second
launch must report `NetBird is already running (PID: …)` without mapping Go.
After terminating the first PID in Payload Manager, retrieve `launcher.log`
again and compare `launcher: starting` PIDs and timestamps. If a new start
line appears, an external component relaunched it; if none appears but the
same PID remains listed, test whether it is actually alive with a duplicate
launch. A rejected duplicate means the original lock is still held. An
acquired lock means the prior process exited or lost its lock. Record the
exact stage, error, errno, PID and lock FD if startup fails. Do not run the
older backup ELF concurrently because it predates locking.

1. **Identity:** launch with the existing `peer.json`/`state.json`, compare the
   dashboard peer ID and assigned IP, and leave the setup key empty if already
   registered.
2. **Duplicate:** while service mode is active, send the ELF again. The second
   launch should report `NetBird is already running (PID: …)` and exit without
   disconnecting the first. Confirm only one process in Payload Manager.
3. **Persistence:** close the sender connection and watch `netbird-ps5.log`
   beyond 240 seconds. The service should remain active and periodically log
   resources.
4. **Echo:** enable the echo rule and a matching NetBird policy. From another
   NetBird Linux peer, run:

   ```bash
   export PS5_NETBIRD_IP='REPLACE_WITH_DASHBOARD_IP'
   printf 'ps5 tunnel test\n' | nc -N "$PS5_NETBIRD_IP" 19001
   ```

   The same text must return. For a 1 MiB integrity/throughput sample:

   ```bash
   dd if=/dev/urandom bs=1M count=1 status=none > /tmp/ps5-test.bin
   sha256sum /tmp/ps5-test.bin
   time sh -c 'cat /tmp/ps5-test.bin | nc -N "$1" 19001 | sha256sum' _ "$PS5_NETBIRD_IP"
   ```

5. **Local service:** enable one explicit web or FTP control forward and its
   policy. From the NetBird Linux peer, run `curl --max-time 10
   "http://$PS5_NETBIRD_IP:18888/"` for the example web service, or
   `nc -vz "$PS5_NETBIRD_IP" 2121` for an FTP control port configured at 2121.
6. **Outbound:** on a separate NetBird Linux peer, run
   `socat TCP-LISTEN:19002,bind=$LINUX_NETBIRD_IP,reuseaddr,fork EXEC:/bin/cat`.
   Configure `outbound_test.address` to that peer's NetBird IP and port 19002,
   enable a NetBird policy permitting the PS5 to reach it, then check for
   `outbound test passed` with latency and verified bytes. For example:

   ```json
   {"outbound_test": {"enabled":true,"address":"REPLACE_WITH_REMOTE_NETBIRD_IP:19002","bytes":65536,"interval":"60s"}}
   ```
7. **Termination:** use Payload Manager to terminate the service, then relaunch.
   Confirm the lock is released and the same peer identity reconnects.
8. **Network recovery:** briefly interrupt Wi-Fi/Ethernet, restore it, and
   observe management, signal, relay and peer status. The service should use
   NetBird's retries or a bounded restart without a second instance.
9. **Stability with NanoDNS:** leave NanoDNS running during a longer service
   session. Watch CPU, heap, goroutines, logs, peer connectivity and DNS
   behavior. One earlier console crash remains unexplained; do not attribute
   it to NetBird without more evidence.

The [application traffic test plan](APPLICATION_TRAFFIC_TESTS.md) gives full
configuration fragments, Fish commands, transfer integrity checks and
authorized/unauthorized NetBird policy tests. All of those features still
require PS5 hardware validation.

The QUIC library reported a restricted UDP receive buffer (requested 7168 KiB,
received 41 KiB) on the validated console, while WebSocket relay connectivity
worked. Shutdown sometimes reported already-closed relay connections. These
observations have not yet prevented the 60-second diagnostic sessions. Socket
cleanup, process memory, interface changes, forwarding ACL behavior, service
longevity and Payload Manager interaction still require hardware validation.

### Pinned dependencies and licensing

`scripts/prepare-wgctrl.sh` copies pinned `wgctrl` source into the ignored
`toolchain/wgctrl` directory and applies `patches/wgctrl-ps5.patch` so kernel
WireGuard requests fail explicitly on PS5. `scripts/prepare-netbird.sh` copies
the pinned NetBird submodule into ignored `toolchain/netbird` and applies
`patches/netbird-ps5.patch`. The PS5 patch also bounds embedded authentication,
disables the SSH server on request and adds a cheap status snapshot. Normal
FreeBSD behavior is preserved. The local copies retain upstream licenses.
`launcher/netbird` is an attributed GPL-3.0 adaptation of the pinned PS5
Tailscale launcher; `launcher/netbird/LICENSE.upstream` is retained. The build
uses the patched Go 1.27.1 runtime, PS5 Payload SDK v0.43, FreeBSD/amd64,
CGO disabled and the `ps5` tag. No generated ELF is committed.

## Current first-time setup and dashboard design (host validated only)

The baseline ELF from `497c834` is preserved locally as `out/netbird-ps5-497c834-hardware-working.elf`. The new source has not run on PS5. At startup the native launcher still takes its advisory instance lock before loading Go. Go creates `/data/netbird` and `config.json` only if absent. Missing CA roots are provisioned from an embedded pinned 113-subject bundle; an existing bundle is left alone. Existing `peer.json`, `state.json`, settings and recovery token are preserved. A new config selects service mode and Automatic forwarding; a migrated config with no `forward_mode` remains Manual.

The native LAN dashboard binds the detected private IPv4 address before the embedded client is created. It uses TLS 1.3, a persisted ECDSA key and a certificate covering that IP. A changed LAN IP renews the certificate using the same key; its new SHA-256 fingerprint must be verified. The native notification gives the address, a memory-only 128-bit pairing code expiring after 30 minutes, recovery-token file path and certificate fingerprint. API routes, including setup and logs, require a valid session or Basic credential. The static login shell contains no private data, allowing browsers that fail to display a Basic prompt to load it. Five failed attempts from one IP cause a one-minute lockout. Form mutations use JSON, a custom header and same-origin validation. The LAN dashboard disarms the initial watchdog and detaches the ELF sender, then remains running while registration retries or NetBird is deliberately disconnected. A registered peer uses its saved private key; successful first registration clears the setup key and pairing code.

The new `patches/wireguard-netstack-ps5.patch` adds gVisor default transport hooks for unmatched TCP and UDP destination ports. `patches/netbird-ps5.patch` exposes them through the embedded API. Exact listeners are selected first, so manual rules and the overlay dashboard retain precedence. The hook is downstream of NetBird's userspace firewall, which must continue applying ACL rules; this placement and policy denial need hardware verification. Automatic mode maps to the same port on loopback by default. Exclusions, ranges and local-address validation limit access. Global TCP and UDP limits are shared with manual forwarding; per-port limits and 256-port evicting accounting caches bound resources. UDP uses one connected endpoint and local socket per 4-tuple, one-second read checks with an idle expiry, and closes sessions on shutdown. Disabling forwarding leaves both dashboards and the NetBird engine active. Mode and TCP rules hot reload; changes that activate or deactivate existing manual UDP listeners need a restart. The build fails if dependency patches do not apply.

The redesigned frontend is embedded HTML, CSS and JavaScript with no CDN. It has Overview, Forwarding, Settings and Logs views; table and form rendering use DOM text nodes to avoid injecting peer names or log content as HTML. The optional JSON editor remains for experienced users. Web access method or port edits are persisted as restart-required changes, and the API rejects disabling both access methods. Connect, Disconnect and Reconnect controls cancel an active engine attempt without stopping the LAN dashboard; SIGTERM still exits the whole process. The dashboard authentication credential can be rotated without touching peer identity. A typed, authenticated identity reset stops the engine before moving peer and state files to owner-only rollback backups and entering setup mode. Explicit UDP rule edits are validated and persisted for the next restart. The new lifecycle and browser behavior require PS5 tests.

The slow-receiver echo stall remains open. Host tests cover ordinary large duplex transfers and some delayed reads, but those run on Linux sockets, not the PS5 netstack. The new forwarding hooks have not been shown to fix or worsen the stall. Continue the controlled tests in [transfer diagnostics](TRANSFER_DIAGNOSTICS.md) and compare application, netstack and relay counters before changing transport behavior.
