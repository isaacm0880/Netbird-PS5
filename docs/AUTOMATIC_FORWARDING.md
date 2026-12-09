# Automatic same-port TCP forwarding feasibility

**Status: investigated, not implemented.** Manual `tcp_forwards` remain the
only way to expose PS5 services; the default is no forwarding. The working
hardware tests used explicit rules for ports 8888 and 8084.

The pinned `client/embed.Client.ListenTCP` calls the embedded netstack's
`ListenTCP` for one exact address and port. Its `wgbackend.NetstackNet` is an
alias of WireGuard's `tun/netstack.Net`, whose gVisor `stack.Stack` field is
private. That public API offers exact-port listeners, but no acceptor for
unbound destination ports. Creating 65,535 listeners would consume too many
resources and conflict with manually configured listeners.

NetBird also has a gVisor `tcp.Forwarder` in
`client/firewall/uspfilter/forwarder`, but it is built on a **different**
gVisor stack for routed traffic. It does not expose accepted connections
from the local userspace WireGuard netstack used by `client/embed`.
Treating it as a catch-all PS5 service listener would bypass the present
application path and could alter ACL behavior or create forwarding loops.

A feasible transparent design would need a reproducible dependency patch to
the pinned WireGuard netstack and NetBird embed API. The new hook would have
to receive only TCP SYNs to the PS5's assigned NetBird address after NetBird
firewall approval, defer to exact-port listeners, reject excluded and
out-of-range ports, enforce global and per-port limits before accepting,
dial only `127.0.0.1:<same port>` or the console's own assigned LAN address,
prevent overlay recursion, preserve half-close, and close cleanly on engine
restart. The gVisor stack would need to coordinate this hook with existing
TCP listeners; a naive `SetTransportProtocolHandler` replacement risks
overriding their protocol handling.

That is a substantial upstream packet-path change. It needs unit tests for
ACL denial, explicit-rule precedence, excluded/ranged ports, listener
conflicts, loop prevention and resource bounds, plus PS5 hardware validation.
It is deliberately deferred while the 100 MiB transfer stall and
notification changes are being validated. No automatic mode option is
accepted by `config.json` yet, so a user cannot accidentally enable an
unreviewed catch-all forward.
