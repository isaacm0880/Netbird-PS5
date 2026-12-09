# PS5 application traffic test plan

These steps have **not yet been verified on PS5 hardware**. The current
hardware result confirms NetBird control connections and WireGuard peer
handshakes, not successful application traffic or forwarding. Keep
`peer.json` and `state.json` unchanged. Do not add an unrestricted LAN proxy.

## Configure explicit listeners

Edit the existing `/data/netbird/config.json` rather than replacing the peer
identity. The following fields enable a bounded echo listener and one web
manager forward. They are disabled by default in the repository example.
The web manager destination shown here works only if it listens on PS5
loopback. If it listens only on the console LAN address, replace
`127.0.0.1:8888` with that **exact address** and port. The configuration
validator rejects an address not assigned to the console.

```json
{
  "mode": "service",
  "echo": {"enabled": true, "port": 19001, "max_connections": 2},
  "tcp_forwards": [
    {"name": "web-manager", "netbird_port": 18888,
     "local_address": "127.0.0.1:8888", "max_connections": 4}
  ],
  "global_connection_limit": 16,
  "connect_timeout": "5s",
  "idle_timeout": "2m"
}
```

These are fields to merge into the existing config. Keep its management URL,
hostname and any other intended settings. Existing registered peers can keep
`setup_key` empty; no new setup key is needed. Restrict the config file to
mode `0600` and do not commit it.

From CachyOS Fish, download and edit the existing config with the console's
existing FTP service, then upload it. Substitute the FTP port you actually
use; the web manager's port 8888 is a separate service.

```fish
cd /home/isaac/Documents/Netbird-PS5
set -l PS5_LAN_IP REPLACE_WITH_CONSOLE_LAN_IP
set -l FTP_PORT REPLACE_WITH_PS5_FTP_PORT
umask 077
curl --fail "ftp://$PS5_LAN_IP:$FTP_PORT//data/netbird/config.json" -o cmd/netbird-ps5/config.local.json
nano cmd/netbird-ps5/config.local.json
python3 -m json.tool cmd/netbird-ps5/config.local.json >/dev/null
chmod 600 cmd/netbird-ps5/config.local.json
curl --fail -T cmd/netbird-ps5/config.local.json "ftp://$PS5_LAN_IP:$FTP_PORT//data/netbird/config.json"
curl -Q 'SITE CHMOD 600 /data/netbird/config.json' "ftp://$PS5_LAN_IP:$FTP_PORT/"
python3 scripts/measure-elf-send.py out/netbird-ps5.elf $PS5_LAN_IP 9021
```

Before starting, grant only the intended NetBird test peer or group access to
PS5 TCP ports **19001 and 18888** in your NetBird policy. Leave other peers
without access to those ports. For the outbound test below, grant the PS5
peer access only to TCP **19002** on the Linux test peer. Do not disable
NetBird policy enforcement or expose the PS5's surrounding LAN.

## Inbound echo and transfer integrity

Run these commands on an **authorized NetBird-connected Linux machine**. Use
the PS5's address shown in the NetBird dashboard, not its LAN address.

```fish
set -gx PS5_NETBIRD_IP REPLACE_WITH_PS5_NETBIRD_IP
ip route get $PS5_NETBIRD_IP
printf 'PS5 overlay echo test\n' | nc -N $PS5_NETBIRD_IP 19001
dd if=/dev/urandom of=/tmp/netbird-echo-test.bin bs=1M count=16 status=none
sha256sum /tmp/netbird-echo-test.bin
/usr/bin/time -f 'elapsed=%e s' sh -c 'cat "$1" | nc -N "$2" 19001 | sha256sum' _ /tmp/netbird-echo-test.bin $PS5_NETBIRD_IP
```

The returned text and SHA-256 hash must match the input. The elapsed time
gives a rough 16 MiB throughput sample; divide 16 MiB by seconds. Confirm
`forward stats: name=echo` records transferred bytes in the PS5 app log.
WireGuard handshakes alone do not pass this test.

## Web file manager forwarding

First confirm the PS5 web manager is reachable on its intended host address
and TCP port 8888. Then, from the authorized NetBird Linux peer:

```fish
curl --noproxy '*' --max-time 15 -v "http://$PS5_NETBIRD_IP:18888/" -o /tmp/ps5-web-response.html
wc -c /tmp/ps5-web-response.html
```

An HTTP response, including an authentication or redirect response, proves
the TCP application path was reached. Inspect any `Location` header before
following it; a redirect to the PS5 LAN address would leave the NetBird
overlay. Check `forward stats: name=web-manager` and the local service logs.

## Outbound application traffic

On the **Linux NetBird peer** that will receive the connection, bind an echo
service only to its NetBird IP. Install `socat` if needed.

```fish
set -gx LINUX_NETBIRD_IP REPLACE_WITH_LINUX_NETBIRD_IP
socat TCP-LISTEN:19002,bind=$LINUX_NETBIRD_IP,reuseaddr,fork EXEC:/bin/cat
```

On the PS5, merge this field into `config.json` and relaunch. Use the Linux
peer's NetBird IP, not its LAN IP:

```json
"outbound_test": {
  "enabled": true,
  "address": "REPLACE_WITH_LINUX_NETBIRD_IP:19002",
  "bytes": 65536,
  "interval": "60s"
}
```

The PS5 log should say `outbound test passed` with connection latency and
verified round-trip bytes. This test uses `embed.Client.Dial`; it checks that
the remote address is a discovered NetBird peer before dialing. Errors or a
skipped test do not establish application connectivity.

## Policy rejection and cleanup

From a **different NetBird-connected peer with no access policy** for the PS5
test ports, run:

```fish
nc -vz -w 5 $PS5_NETBIRD_IP 19001
nc -vz -w 5 $PS5_NETBIRD_IP 18888
```

Both connections must fail. Keep the authorized peer's successful echo and
web result for comparison. A denial may be a timeout rather than an immediate
refusal. Do not change the client's ACL or firewall settings to make the test
pass. After testing, remove the echo and forwarding entries and disable the
outbound test, or restore the previous config. Payload Manager termination
and relaunch should keep the same peer identity and assigned NetBird IP.
