# NetBird for PS5

Experimental, unofficial NetBird connectivity for **jailbroken PlayStation 5** consoles. This project is in the **research and bootstrap stage**: there is no functional PS5 NetBird payload or release yet.

This is not affiliated with Sony or NetBird. Do not run unreviewed privileged payloads on a console.

## Goal

Connect a jailbroken PS5 to an existing NetBird network **without a PS5 TUN device**, initially to make selected PS5 services (FTP, payload loader and web tools) reachable from authorized NetBird peers. Longer-term goals include Remote Play UDP forwarding and outbound localhost forwards for remote services.

This is **not intended to be a system-wide VPN**. Games, PSN and system applications will not automatically use NetBird networking.

## Initial milestones

- [ ] **M0: Platform probe.** Build a minimal PS5 ELF payload that logs the firmware/kernel details, confirms the Go runtime can initialize, and exits cleanly.
- [ ] **M1: NetBird startup.** Prove that a userspace NetBird client can initialize in the patched PS5 Go environment without a TUN device; establish management/signaling connectivity.
- [ ] **M2: Enrollment and persistence.** Register with a setup key or supported login flow and persist peer identity under `/data/netbird`.
- [ ] **M3: Inbound TCP forwarding.** Make an explicitly allowlisted PS5 TCP service accessible over the overlay; validate access policy, isolation and cleanup.
- [ ] **M4: UDP and outbound forwards.** Add Remote Play/streaming UDP forwarding and local PS5-to-peer services.
- [ ] **M5: User experience.** Local web status/configuration page, optional home-screen shortcut and reproducible signed releases.

**Gate:** Do not call a milestone complete based on a cross-compile alone. Record on-console logs and verification for each.

## Technical direction

The [PS5 Tailscale project](https://github.com/holdmysocks/ps5-tailscale) documents a working Go-in-ELF approach, including a PS5-specific FreeBSD/amd64 runtime patch, position-independent Go image loader, signal/syscall compatibility, logging, DNS and TLS-root workarounds, thread scheduling and network recovery. Review its [technical notes](https://github.com/holdmysocks/ps5-tailscale/blob/main/docs/TECHNICAL.md) and [build instructions](https://github.com/holdmysocks/ps5-tailscale/blob/main/docs/BUILDING.md) before implementation.

NetBird's [userspace netstack mode](https://github.com/netbirdio/netbird) and [`client/link` (nblink)](https://github.com/netbirdio/netbird/tree/main/client/link) are candidate integration points. As documented upstream, nblink is currently **outbound HTTP only**, so it cannot by itself expose PS5 FTP/Remote Play services; inbound TCP/UDP forwarding needs separate implementation or integration.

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

## Status

Planning and scaffolding only. No PS5 ELF payload has been built or tested.
