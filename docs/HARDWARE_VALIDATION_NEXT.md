# Next PS5 hardware validation

The `dff30f2` ELF is preserved as
`out/netbird-ps5-dff30f2-hardware-working.elf`. The new ELF has passed host,
race, native lock and cross-compilation checks, but has not yet run on PS5.
Keep `/data/netbird/peer.json` and `state.json` intact. Do not launch both
ELFs simultaneously.

From the repository on the CachyOS Fish host, manually send the new ELF only
when ready:

```fish
set PS5_LAN_IP 192.168.0.212
set PS5_NB_IP REPLACE_WITH_ASSIGNED_NETBIRD_IP
python3 scripts/measure-elf-send.py out/netbird-ps5.elf $PS5_LAN_IP 9021
```

Check existing identity/IP, web forwards, NanoDNS coexistence, duplicate
rejection and Payload Manager termination first. Keep NetBird ACLs unchanged.
Then test the normal and delayed-read echo from an authorized NetBird peer:

```fish
python3 scripts/test-overlay-tcp.py $PS5_NB_IP 19001 --mib 100 --timeout 60 --total-timeout 300
python3 scripts/test-overlay-tcp.py $PS5_NB_IP 19001 --mib 100 --timeout 60 --total-timeout 300 --read-delay 0.002
```

The second command deliberately pauses after every receive call. Record its
send and receive bytes, read-call count and elapsed time, plus the matching
PS5 `connection progress` and `echo id` lines. Try a smaller delay such as
`0.0005` if the 2 ms case stalls. Distinguish time without socket progress
from the 300-second whole-transfer cap. The test uses TCP in both directions
and does not attribute a stall to NetBird solely from a timeout.

To inspect browser connection cleanup, load the forwarded PS5 web page, close
its tabs, and compare `forward stats` active/rejected counters over more than
the rule's `idle_timeout`. A rule with `max_connections:4` can reject new
browser sockets while four keep-alive connections are active. Configure a
per-rule idle timeout such as `20s` only if it is long enough for expected
uploads and downloads; confirm the active count returns to zero.

For the optional web interface, set `"web":{"enabled":true,"port":19080}`
in a local copy of the existing service config and restart the payload. The
service creates `/data/netbird/web-token` with mode `0600`; retrieve it using
trusted console file access. An anonymous request should return 401:

```fish
curl --silent --output /dev/null --write-out '%{http_code}\n' http://$PS5_NB_IP:19080/api/status
```

Open `http://<PS5 NetBird IP>:19080/` in a browser and authenticate as
`netbird` with the token. Verify status, peers, counters and safe log tail.
Change a TCP forwarding rule in the page and confirm the listener changes
without an engine restart. Submit an invalid port and confirm the previous
rule still works. Verify an unauthorized NetBird peer cannot reach the page.
The web listener is disabled by default and should only be enabled with a
restrictive NetBird ACL.

For UDP forwarding, first identify a dedicated local PS5 UDP service that
returns a known test datagram. Do **not** use NanoDNS port 53 as a convenience
test target. Add a single explicit `udp_forwards` rule for that local service,
restart, permit only the intended peer and UDP port in NetBird's ACL, then
compare allowed and denied peer results. UDP forwarding is untested on PS5.
