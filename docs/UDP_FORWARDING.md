# Explicit UDP forwarding

`udp_forwards` is disabled by default. Each rule listens only through
`client/embed.ListenUDP` on the assigned NetBird interface. NetBird's
userspace firewall and network ACLs remain enabled. Inbound datagrams are
sent through a dedicated host UDP socket to a validated loopback address or
an address assigned to the PS5 itself. The host's DNS, routes and port 53
are untouched. A rule cannot target an arbitrary LAN host.

Example for an explicitly permitted local service:

```json
"udp_forwards": [
  {"name":"local-udp","netbird_port":19002,"local_address":"127.0.0.1:19002","max_sessions":8,"idle_timeout":"30s"}
]
```

The source NetBird IP and source UDP port identify a session. The session
retains one host UDP socket so replies return to the correct overlay peer.
The global limit defaults to 64 sessions; per-rule limit defaults to 16.
Both are checked before opening a socket. Sessions expire after no datagrams
for the rule's idle timeout (5 seconds to 10 minutes); all sockets close on
shutdown or engine restart. UDP is datagram-oriented: delivery and ordering
are not guaranteed, and a remote application must retry as needed.

Changing UDP rules or the UDP session limit currently requires a full
service restart. TCP and echo rules retain their existing hot-reload support.
Set the NetBird access policy for the intended peer and UDP destination port
before testing. An allowed peer should receive responses from the local
service; a denied peer should time out. This code has host socket and race
tests but has **not** been validated on PS5 hardware. It does not yet cover
Remote Play discovery or multi-port session protocols.
