# Bundled CA trust store

`ca-certificates.crt` is the PEM TLS trust extraction from CachyOS
`ca-certificates-mozilla` 3.134-1.1 (Mozilla NSS trust data), captured
2026-12-09. It contains 113 subjects and has SHA-256
`c64ccc462c38e5e2f387ad8f00026890b6390736093f36e12ba4b09eaa49d427`.
The source package is licensed under MPL-2.0. See
https://www.mozilla.org/en-US/MPL/2.0/ and
https://wiki.mozilla.org/CA/Included_Certificates.

This snapshot is only installed when `/data/netbird/ca-certificates.crt` is
missing. Operators can update that file with a newer reviewed bundle. TLS
verification remains enabled. The bundle will age and needs periodic refresh
as roots change.
