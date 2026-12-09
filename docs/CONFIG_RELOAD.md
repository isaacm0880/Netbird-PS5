# Forwarding configuration reload

Persistent service mode checks `/data/netbird/config.json` every 10 seconds.
A changed file is fully parsed and validated before any listener changes. A
`SIGHUP` also requests a check. Use an atomic rename when uploading a new
configuration so the service sees one complete file; retain mode `0600`.

`tcp_forwards`, `echo`, `notifications` and `notification_loss_after` can
change live. New TCP ports are bound before
any active listener is changed. If a bind fails, newly opened listeners close
and the previous configuration continues. A changed rule on the same NetBird
port updates the target and connection limit for **new** connections. Already
accepted connections retain their original target and stay open. Removing a
rule closes its listener; existing accepted connections can finish. The
global connection limit still applies across all rules.

Changing management identity, hostname, mode, logging,
timeouts, outbound tests, UDP forwarding rules, UDP session limits, global TCP
connection limit, or other settings requires
a full service restart. The reload is rejected and logged; it never restarts
the engine or rewrites `peer.json` or `state.json`. An engine initially started
with no inbound listeners has `BlockInbound=true`; enabling the first inbound
rule therefore requires a restart. This preserves the engine's ACL behavior.

Example manual test on PS5: keep the existing config and identity files,
upload a valid config with one added rule using your usual file manager or FTP
client, and wait up to 10 seconds. Check `/data/netbird/netbird-ps5.log` for
`configuration reload applied`. Test the new NetBird port, then remove the
rule and check for `overlay listener removed`. A malformed config should
produce `configuration reload rejected` while the previous port continues to
work. Do not remove your working config until the replacement is ready.

Automatic catch-all forwarding remains unavailable; see
[the netstack investigation](AUTOMATIC_FORWARDING.md).
