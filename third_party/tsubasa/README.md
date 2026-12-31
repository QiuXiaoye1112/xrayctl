Source: [MetaCubeX/mihomo, transport/tsubasa, 5b5893115515](https://github.com/MetaCubeX/mihomo/tree/5b5893115515/transport/tsubasa).
GPLv3, see LICENSE and doc.go. Only non-test Go files are included.
The parent module remains pinned in go.mod for the shared support packages.

Local changes by xrayctl, 2026-12-31: config.go, datagram.go and ipv4.go add
an optional IPv4 callback after DATA reordering, a session-bound reply and
a client sender for interoperability tests. No changes to the handshake or
wire format. DNS policy lives in internal/protocol/tsubasa.
