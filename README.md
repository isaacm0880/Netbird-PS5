# NetBird for PS5

Experimental, unofficial NetBird connectivity for **jailbroken PlayStation 5** consoles. On firmware 13.60 the embedded client has authenticated and registered with NetBird Cloud, connected to management, signalling and WebSocket relays, discovered peers, established direct WireGuard handshakes, and completed 60-second diagnostic sessions. Inbound and outbound TCP traffic, web interfaces, remote access and a 100 MiB verified echo transfer have worked on hardware. The new first-time dashboard and automatic forwarding paths have only host-side validation.

This is not affiliated with Sony or NetBird. Do not run unreviewed privileged payloads on a console.

## Goal

Connect a jailbroken PS5 to an existing NetBird network **without a PS5 TUN device**, initially to make selected PS5 services (FTP, payload loader and web tools) reachable from authorized NetBird peers. Longer-term goals include Remote Play UDP forwarding and outbound localhost forwards for remote services.

This is **not intended to be a system-wide VPN**. Games, PSN and system applications will not automatically use NetBird networking.

## Initial milestones

- [x] **M0: Platform probe.** A minimal PS5 ELF has initialized the patched Go runtime on hardware and exited. Networking validation continues with the updated probe.
- [x] **M1: NetBird startup.** The embedded client registered, connected and completed diagnostic sessions on hardware without CGO or a TUN.
- [x] **M2: Enrollment and persistence.** Peer identity and assigned NetBird IP survived multiple launches.
- [ ] **M3: Inbound TCP forwarding.** Explicit forwards reached PS5 web services on hardware; ACL denial and extended cleanup still need validation.
- [ ] **M4: UDP and outbound forwards.** Add Remote Play/streaming UDP forwarding and local PS5-to-peer services.
- [ ] **M5: User experience.** Local web status/configuration page, optional home-screen shortcut and reproducible signed releases.

**Gate:** Do not call a milestone complete based on a cross-compile alone. Record on-console logs and verification for each.

## Technical direction

The [PS5 Tailscale project](https://github.com/holdmysocks/ps5-tailscale) documents a working Go-in-ELF approach, including a PS5-specific FreeBSD/amd64 runtime patch, position-independent Go image loader, signal/syscall compatibility, logging, DNS and TLS-root workarounds, thread scheduling and network recovery. Review its [technical notes](https://github.com/holdmysocks/ps5-tailscale/blob/main/docs/TECHNICAL.md) and [build instructions](https://github.com/holdmysocks/ps5-tailscale/blob/main/docs/BUILDING.md) before implementation.

NetBird's [embedded client](https://github.com/netbirdio/netbird/tree/main/client/embed) is the preferred integration point. It enables userspace WireGuard/netstack and provides overlay `Dial`, `ListenTCP` and `ListenUDP`. [`client/link` (nblink)](https://github.com/netbirdio/netbird/tree/main/client/link) demonstrates an unprivileged embedded client, but its own forwarding layer is outbound HTTP only. Inbound PS5 service forwarding will use the embedded listeners with explicit allowlists.

### Important technical unknowns

1. Can the selected NetBird Go version and transitive dependencies compile with the patched PS5 Go runtime and `CGO_ENABLED=0`?
2. Do NetBird's system/network assumptions work with the PS5's FreeBSD-9-derived syscall interface and the PS5 runtime shims?
3. Can management/signaling, DNS, TLS roots, ICE/STUN and WireGuard networking work from the sandboxed payload?
4. How can inbound NetBird TCP/UDP packets be delivered to existing localhost services without exposing them outside explicit rules?
5. Can the payload suspend/recover safely and avoid starving game/system threads?

## Repository policy

- Develop on feature branches and submit draft PRs; keep `main` stable.
- Do not commit setup keys, tokens, WireGuard private keys, peer state, system logs or console identifiers.
- Pin NetBird/Go/SDK source versions and document any upstream modifications.
- Preserve upstream copyright and license notices for reused code; the reference PS5 Tailscale project uses **GPL-3.0**.
- Run network and parser tests on a development machine before sending experimental ELFs to hardware.
- Ensure test payloads have bounded runtime and safe thread scheduling.

## References

- [holdmysocks/ps5-tailscale](https://github.com/holdmysocks/ps5-tailscale)
- [PS5 Tailscale technical details](https://github.com/holdmysocks/ps5-tailscale/blob/main/docs/TECHNICAL.md)
- [NetBird upstream](https://github.com/netbirdio/netbird)
- [NetBird nblink](https://github.com/netbirdio/netbird/tree/main/client/link)
- [NetBird embedded client](https://github.com/netbirdio/netbird/tree/main/client/embed)

## Status

The patched Go 1.27.1 toolchain and PS5 Payload SDK v0.43 ran on firmware 13.60. The 20-iteration probe passed six consecutive hardware executions: 120/120 TCP round trips and 162/162 total tests. The client used scheduling class 3/767, verified TLS roots, registered with NetBird Cloud and appeared in the dashboard. It reached direct peers and completed 60-second diagnostic sessions with clean application shutdown. Repeated launches retained the same identity and NetBird IP. The persistent service later passed startup, duplicate rejection and termination tests. Hardware-validated binaries are preserved locally as `out/netbird-probe-m0-working.elf`, `out/netbird-ps5-first-hardware.elf`, `out/netbird-ps5-hardware-working.elf` and `out/netbird-ps5-service-hardware-working.elf`. See [architecture and test notes](docs/ARCHITECTURE.md).


## Experimental NetBird payload

`./scripts/build-netbird-ps5.sh` builds `out/netbird-ps5.elf` separately from
the tested networking probe. It uses NetBird's `client/embed` userspace
WireGuard/netstack mode and safe scheduling. Existing configurations keep the
bounded 60-second diagnostic mode. Explicit `"mode":"service"` enables a
persistent service with reconnect monitoring. The new native process lock,
service mode, TCP forwarding and application traffic tests have passed host
tests and cross-compilation. Persistent service, identity reuse, WireGuard,
resource logs, duplicate rejection and clean termination were also confirmed
on PS5 with `8e4384b`. Later hardware tests confirmed inbound/outbound TCP,
web manager transfers on port 8888, Payload Manager access on port 8084,
remote access outside the LAN, network interruption recovery and NanoDNS
coexistence. A 10 MiB echo passed; a 100 MiB echo stalled after 3,584,640
correct bytes. See the [transfer diagnostics](docs/TRANSFER_DIAGNOSTICS.md) and
[architecture and test notes](docs/ARCHITECTURE.md) for configuration and
manual tests.

**Resolved startup regression:** the 2026-12-09 service
ELF built from `4b5d2e3` acquired a native lock on hardware but failed before
its first application log line. The updated diagnostic ELF reports startup
stages, errors, numeric errno where available, and process lifecycle events
to the launcher log and ELF sender. It keeps the sender attached until the
service is active. Hardware testing confirmed startup, Payload Manager
termination, SIGTERM cancellation and lock release. The exact earlier failing
operation was not isolated. The `8e4384b` ELF is preserved locally as
`out/netbird-ps5-service-hardware-working.elf`. Hardware testing of `55c1d10`
confirmed prompt sender EOF while NetBird stayed online, duplicate rejection,
Payload Manager termination and identity/IP reuse. That ELF is backed up as
`out/netbird-ps5-sender-eof-hardware-working.elf`. Its 39,066,424-byte upload
took 14.771 seconds; mapping/relocation took 18 ms and the service was active
at elapsed_ms=1572. Connected, duplicate, shutdown, startup, sustained-loss
and reconnection notifications and automatic network recovery have since
worked on hardware. Testing of `dff30f2` confirmed live addition of a TCP
forward, a 10 MiB echo in 1.66 seconds and a 100 MiB echo in 14.41 seconds,
both with matching SHA-256 hashes. A slow-receiver variant timed out on a PS5
echo write; see [transfer diagnostics](docs/TRANSFER_DIAGNOSTICS.md).
Long-term stability remains unverified. The validated `dff30f2` ELF is
preserved as `out/netbird-ps5-dff30f2-hardware-working.elf`.

## Fresh installation (new build; PS5 validation pending)

1. Launch `out/netbird-ps5.elf` through the ELF loader or Payload Manager. Do not run a second copy alongside it.
2. The payload creates `/data/netbird` and an owner-only default configuration, installs embedded CA roots if needed, and starts the native LAN dashboard **before** attempting NetBird registration. The startup watchdog is disarmed once the dashboard is ready.
3. Read the PS5 notifications for the detected local HTTPS address, a temporary pairing code, the recovery code file location and the dashboard certificate fingerprint. Open `https://<PS5-LAN-IP>:19080/` from a phone or computer on the same LAN. Verify the displayed certificate fingerprint before entering a setup key. The recovery credential is in `/data/netbird/web-token` (mode `0600`).
4. Sign in, select NetBird Cloud or a self-hosted HTTPS management URL, enter a setup key and choose a forwarding mode. The setup key is removed from configuration after a persistent peer identity has been written. The page remains available if registration fails, so the form can be corrected and retried.
5. After connection, use the assigned NetBird IP. The overlay dashboard is `http://<NetBird-IP>:19080/` for administrator peers allowed by NetBird ACLs. The local LAN dashboard continues to work during NetBird disconnections.

The self-signed LAN certificate is not automatically trusted by browsers. Its fingerprint is shown on the PS5 and in `launcher.log`; verify it before submitting credentials. The setup key travels inside that TLS connection. If you cannot verify the fingerprint, use a trusted local PS5 file-access method to copy the certificate and verify it before setup. Pairing codes expire after 30 minutes; the persistent recovery token remains available in the owner-only file. No router mapping is created.

### Configuration and migration

The [example configuration](cmd/netbird-ps5/config.example.json) shows new-install defaults. A missing config creates service mode, both dashboard access methods and **Automatic** forwarding. Existing `config.json` files are left intact. If an existing config omits `forward_mode`, it remains **Manual**, so upgrades do not broaden exposure. An omitted `web.lan_enabled` remains false; enable it explicitly to add a native LAN listener. Existing `peer.json`, `state.json` and certificate bundles are never regenerated or replaced merely for upgrade. Keep these files and permissions intact.

`forward_mode` accepts `automatic`, `manual`, `disabled`. Automatic forwards eligible TCP ports and experimental UDP flows to the same port on `auto_local_ip` (default `127.0.0.1`) after the NetBird userspace ACL firewall. `auto_excluded_ports` and `auto_port_ranges` narrow the set; `manual_overrides` enables exact TCP/UDP rules to take priority. The dashboard port is always reserved. Disabled mode leaves NetBird and the dashboard running. An existing service bound only to the PS5 LAN IP needs a manual override to that assigned IP, or an explicit `auto_local_ip` change. Automatic forwarding can expose sensitive FTP and payload-loader ports to peers allowed by NetBird policies; review those policies first.

The dashboard uses form-based TCP rule management with validated hot reload and rollback. Explicit UDP rules can be edited in the dashboard, validated and saved, but require a restart. Dashboard access/port, hostname, management URL, limits, timeout and logging changes require a restart; the API refuses to disable both dashboard access methods. Notifications and TCP forwarding settings apply immediately. The optional diagnostic mode and manual forwards remain available. See [dashboard details](docs/WEB_INTERFACE.md), [automatic forwarding](docs/AUTOMATIC_FORWARDING.md), [application tests](docs/APPLICATION_TRAFFIC_TESTS.md) and [transfer diagnostics](docs/TRANSFER_DIAGNOSTICS.md).

### Known limits

The native LAN listener binds the detected IP at launch. If the address changes or no private LAN address is available, a restart may be needed. Automatic TCP and UDP forwarding, first-time pairing, Brave login, and the new dashboard require PS5 testing. UDP catch-all especially needs ACL-denial, large-datagram and cleanup checks. The slow-receiver 100 MiB echo stall remains unresolved; a normal 100 MiB transfer succeeded on hardware. Identity reset requires a typed confirmation and retains owner-only rollback copies; it and setup-key re-enrolment need PS5 validation. The older bounded diagnostic mode is unchanged. System DNS, host routing, NanoDNS and kernel TUN operations are not modified.

### Manual PS5 smoke test

From CachyOS Fish, after checking the ELF path and without launching an older service concurrently:

```fish
set -l PS5_LAN_IP 192.168.0.212
nc -N $PS5_LAN_IP 9021 < out/netbird-ps5.elf
```

For first setup, open the HTTPS URL in the notification and verify its certificate fingerprint. With an existing identity, verify that the same NetBird IP returns and no new setup key is requested. Launch the ELF a second time and confirm native duplicate rejection. Test the dashboard during an intentional Disconnect, reconnect, and a temporary PS5 network interruption. For application traffic use the exact commands in [application traffic tests](docs/APPLICATION_TRAFFIC_TESTS.md), plus a denied peer to confirm ACL enforcement. Stop through Payload Manager and confirm a subsequent relaunch succeeds. Keep NanoDNS enabled during the longer-running test. **Do not treat host tests or an online dashboard indicator as proof of application traffic.**
