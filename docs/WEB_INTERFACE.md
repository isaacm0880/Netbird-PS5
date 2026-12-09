# Overlay web status and configuration

The web interface is disabled by default. To enable it, set `"mode":"service"`
and `"web":{"enabled":true,"port":19080}` in `/data/netbird/config.json`,
then restart the service. It listens with `client/embed.ListenTCP` on the
assigned NetBird address only. It does not open a physical LAN listener.
Allow only the intended administrator peers to TCP port 19080 in NetBird's
access policy. NetBird ACL enforcement remains enabled.

On first launch with web enabled, the service creates
`/data/netbird/web-token` with mode `0600`. It contains a random 64-character
hexadecimal password for HTTP Basic authentication. The username is
`netbird`. Retrieve the token through your existing trusted PS5 file access
method and enter it in the browser's Basic authentication prompt. The token
is never logged or returned by the web API. If the file exists but has unsafe
permissions or an invalid value, web startup fails rather than opening an
unauthenticated interface. The web listener is limited to eight concurrent
HTTP connections, has request and idle timeouts, and rejects cross-origin
configuration writes.

The page shows management and signalling connectivity, assigned NetBird IP,
PID, uptime, peers, active web connections, TCP and UDP forwarding counters,
and the configured rules. It offers a safe diagnostic log tail containing
only selected status and traffic lines; credentials and raw upstream logs are
not served. Rule edits can add, modify and remove **TCP** forwards and the
echo listener through the existing validated reload transaction. An edit is
written to `config.json` with mode `0600`, applied, and restored if binding
fails. Existing accepted connections retain their original target. Web
notification settings apply to the running Go service; native launcher
notifications use the new setting on the next launch.

UDP rules and the web port require a full service restart. The web page
shows UDP rules read-only. Neither the page nor its API exposes the setup key,
stored WireGuard private key, state file, or web token.

For a manual hardware check, enable the page in an ignored local copy of the
existing config while preserving `peer.json` and `state.json`; restart the
payload through Payload Manager. From a NetBird peer allowed by policy, visit
`http://<PS5-NetBird-IP>:19080/`. Confirm an anonymous request receives HTTP
401, then authenticate as `netbird` with the token file. Change a TCP rule
using the page and confirm the rule works without an engine restart. Submit
an invalid port or conflicting rule and confirm the page reports rejection
while the prior rule continues to work. Confirm a peer denied by NetBird
policy cannot reach the page. These checks have **not** yet run on PS5.
