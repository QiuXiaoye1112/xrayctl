import asyncio
import base64
from contextlib import ExitStack, contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from importlib.machinery import SourceFileLoader
from importlib.util import module_from_spec, spec_from_loader
import json
import os
from pathlib import Path
import select
import socket
from socketserver import BaseRequestHandler, UDPServer
import struct
import subprocess
import sys
import threading
import time
from unittest.mock import AsyncMock, Mock, patch
from urllib.parse import parse_qs, unquote, urlsplit


LOOPBACK = "127.0.0.1"
HTTP_PAYLOAD = bytes(range(256)) * 512
UDP_PAYLOAD = b"SS2022 UDP echo through public port"


@contextmanager
def process(root, name, *command):
    with (root / f"{name}.log").open("w") as log:
        child = subprocess.Popen(command, stdout=log, stderr=subprocess.STDOUT, cwd=root)
        try:
            yield child
        finally:
            if child.poll() is None:
                child.terminate()
                try:
                    child.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    child.kill()
                    child.wait()


def wait_for_tcp(port, child):
    deadline = time.monotonic() + 5
    while time.monotonic() < deadline and child.poll() is None:
        try:
            with socket.create_connection((LOOPBACK, port), 0.2):
                return
        except OSError:
            time.sleep(0.05)
    raise AssertionError(f"TCP port {port} did not start (process status {child.poll()})")


def reserve_ports(count, with_udp=False):
    with ExitStack() as stack:
        ports = []
        while len(ports) < count:
            tcp = stack.enter_context(socket.socket())
            tcp.bind((LOOPBACK, 0))
            port = tcp.getsockname()[1]
            if with_udp:
                udp = stack.enter_context(socket.socket(type=socket.SOCK_DGRAM))
                try:
                    udp.bind((LOOPBACK, port))
                except OSError:
                    continue
            ports.append(port)
        return ports


def check_wire(root, relay):
    public_port, backend_port = reserve_ports(2)
    command = (relay, "-s", LOOPBACK, "-p", str(public_port), "--backend-port", str(backend_port))
    with socket.create_server((LOOPBACK, backend_port)) as backend, process(root, "wire-relay", *command) as child:
        wait_for_tcp(public_port, child)
        raw = b"GET /path?q=1 HTTP/1.1\r\nHost: example.com\r\nConnection: keep-alive\r\n\r\n"
        upgrade = (
            b"GET / HTTP/1.1\r\nHost: example.com\r\nuPgRaDe: WebSocket\r\n"
            b"Connection: Upgrade\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n"
            b"Content-Length: 1\r\n\r\n"
        )
        request_payload = b"\x00\xff\r\n\r\n" + HTTP_PAYLOAD
        response_payload = b"\xf0\x00reply\r\n\r\n"
        for request, status in ((raw, b"200 OK"), (upgrade, b"101 Switching Protocols")):
            with socket.create_connection((LOOPBACK, public_port), 3) as client:
                client.sendall(request[:-1])
                assert not select.select([backend], [], [], 0.05)[0], "dialed backend before full header"
                client.sendall(request[-1:] + request_payload)
                client.shutdown(socket.SHUT_WR)
                backend.settimeout(3)
                upstream, _ = backend.accept()
                with upstream, upstream.makefile("rb") as upstream_reader:
                    upstream.settimeout(3)
                    assert upstream_reader.read() == request_payload, "altered the TCP payload"
                    upstream.sendall(response_payload)
                    upstream.shutdown(socket.SHUT_WR)
                with client.makefile("rb") as reply:
                    headers, body = reply.read().split(b"\r\n\r\n", 1)
                assert headers.startswith(b"HTTP/1.1 " + status)
                assert body == response_payload
                if request == upgrade:
                    assert b"Sec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" in headers

        for request in (b"not HTTP\r\n\r\n", b"GET / HTTP/1.1\r\nHost: " + b"x" * 8192 + b"\r\n\r\n"):
            with socket.create_connection((LOOPBACK, public_port), 3) as client:
                client.sendall(request)
                try:
                    assert client.recv(1) == b"", "malformed request accepted"
                except ConnectionResetError:
                    pass
            assert not select.select([backend], [], [], 0)[0], "malformed request reached backend"
    print("ok - fragmented headers, coalesced binary payloads, half-close and invalid headers")


async def check_half_close(relay, first_fin):
    loop = asyncio.get_running_loop()
    upstream_ready = loop.create_future()
    backend = await asyncio.start_server(
        lambda reader, writer: upstream_ready.set_result((reader, writer)), LOOPBACK, 0
    )
    backend_port = backend.sockets[0].getsockname()[1]
    handler = loop.create_future()

    def accept(reader, writer):
        handler.set_result(asyncio.create_task(relay.handle_client(reader, writer, backend_port)))

    public = await asyncio.start_server(accept, LOOPBACK, 0, limit=relay.HEADER_LIMIT)
    relay_sockets = []
    close_writer = relay.close_writer

    async def track_close(writer):
        relay_sockets.append(writer.get_extra_info("socket"))
        await close_writer(writer)

    async with backend, public:
        with patch.object(relay, "close_writer", track_close):
            client = await asyncio.open_connection(LOOPBACK, public.sockets[0].getsockname()[1])
            upstream = None
            try:
                client[1].write(b"GET / HTTP/1.1\r\nHost: localhost\r\n\r\nrequest")
                upstream = await asyncio.wait_for(upstream_ready, 2)
                assert await asyncio.wait_for(upstream[0].readexactly(7), 2) == b"request"
                upstream[1].write(b"reply")
                header = await asyncio.wait_for(client[0].readuntil(relay.HEADER_END), 2)
                assert header.startswith(b"HTTP/1.1 200 OK")
                assert await asyncio.wait_for(client[0].readexactly(5), 2) == b"reply"

                first, remaining = (client, upstream) if first_fin == "client" else (upstream, client)
                first[1].write_eof()
                assert await asyncio.wait_for(remaining[0].read(1), 2) == b"", "FIN was not forwarded"

                # The transfer lasts longer than one idle interval, with regular progress.
                for payload in (b"a", b"b", b"c"):
                    await asyncio.sleep(relay.HALF_CLOSE_IDLE_TIMEOUT / 2)
                    remaining[1].write(payload)
                    assert await asyncio.wait_for(first[0].readexactly(1), 2) == payload

                # Leave the peer's writer open and idle until the relay closes both sockets.
                task = await asyncio.wait_for(handler, 2)
                await asyncio.wait_for(asyncio.shield(task), 2)
                assert len(relay_sockets) == 2
                assert all(sock.fileno() == -1 for sock in relay_sockets), f"{first_fin} FIN leaked an FD"
            finally:
                for peer in (client, upstream):
                    if peer is not None:
                        peer[1].close()
                        await asyncio.wait_for(peer[1].wait_closed(), 2)


async def check_relay_lifecycle(path):
    loader = SourceFileLoader("obfs_relay_under_test", str(path))
    relay = module_from_spec(spec_from_loader(loader.name, loader))
    loader.exec_module(relay)
    relay.HALF_CLOSE_IDLE_TIMEOUT = 0.4
    relay.WRITE_STALL_TIMEOUT = 0.1
    relay.CLOSE_TIMEOUT = 0.1

    await check_half_close(relay, "client")
    await check_half_close(relay, "backend")

    async def stall():
        await asyncio.Future()

    reader = asyncio.StreamReader()
    reader.feed_data(b"pending write")
    writer = Mock(drain=AsyncMock(side_effect=stall), wait_closed=AsyncMock(side_effect=stall))
    writer.transport.get_write_buffer_size.return_value = 1
    pump = asyncio.create_task(relay.copy_stream(reader, writer, lambda: None))
    done, _ = await asyncio.wait((pump,), timeout=2)
    assert pump in done and isinstance(pump.exception(), asyncio.TimeoutError), "write stall did not time out"
    await asyncio.wait_for(relay.close_writer(writer), 2)
    writer.close.assert_called_once_with()
    writer.transport.abort.assert_called_once_with()
    print("ok - either FIN preserves progressing traffic, idle sockets close, and blocked writes time out")


class HttpTarget(BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200)
        self.send_header("Content-Length", str(len(HTTP_PAYLOAD)))
        self.end_headers()
        self.wfile.write(HTTP_PAYLOAD)


class UdpTarget(BaseRequestHandler):
    def handle(self):
        packet, transport = self.request
        transport.sendto(packet, self.client_address)


@contextmanager
def target(server, handler):
    with server((LOOPBACK, 0), handler) as instance:
        thread = threading.Thread(target=instance.serve_forever, daemon=True)
        thread.start()
        try:
            yield instance.server_address[1]
        finally:
            instance.shutdown()
            thread.join()


def check_udp(socks_port, target_port):
    with socket.create_connection((LOOPBACK, socks_port), 3) as control, control.makefile("rb") as reply:
        control.sendall(b"\x05\x01\x00")
        assert reply.read(2) == b"\x05\x00"
        control.sendall(b"\x05\x03\x00\x01" + b"\x00" * 6)
        assert reply.read(4) == b"\x05\x00\x00\x01"
        relay_ip = socket.inet_ntoa(reply.read(4))
        relay_port = struct.unpack("!H", reply.read(2))[0]
        udp_header = b"\x00\x00\x00\x01" + socket.inet_aton(LOOPBACK) + struct.pack("!H", target_port)
        with socket.socket(type=socket.SOCK_DGRAM) as client:
            client.settimeout(5)
            client.sendto(udp_header + UDP_PAYLOAD, (LOOPBACK if relay_ip == "0.0.0.0" else relay_ip, relay_port))
            assert client.recv(1024) == udp_header + UDP_PAYLOAD


def write_json(path, config):
    path.write_text(json.dumps(config))
    return path


def check_clients(root, repo, relay, xray, mihomo, http_target, udp_target):
    port, backend_port, api, xray_socks, bad_socks, mihomo_socks = reserve_ports(6, with_udp=True)
    inbound = json.loads((repo / "tests/fixtures/protocols/shadowsocks.json").read_text())
    inbound["port"] = backend_port
    tag = inbound["tag"]
    config = write_json(root / "ss-server.json", {
        "api": {"tag": "api", "listen": f"{LOOPBACK}:{api}", "services": ["StatsService"]},
        "stats": {}, "policy": {"levels": {"0": {"statsUserUplink": True, "statsUserDownlink": True}}},
        "inbounds": [inbound], "outbounds": [{"protocol": "freedom", "settings": {
            "finalRules": [{"ip": ["127.0.0.1/32"], "action": "allow"}],
        }}],
    })
    meta = write_json(root / "ss-meta.json", {
        "schema": 4, "certificates": {}, "managedResources": {},
        "migrations": {"legacyCertScanV1": True, "legacyCertbotSymlinkV1": True},
        "inbounds": {tag: {"host": LOOPBACK, "obfs": {
            "enabled": True, "type": "http", "host": "obfs.example.com", "listen": LOOPBACK,
            "port": port, "localPort": backend_port,
        }}},
    })
    udp_config = root / "ss-udp.json"
    env = dict(os.environ, XRAYCTL_CONFIG_FILE=str(config), XRAYCTL_META_FILE=str(meta),
               XRAYCTL_OBFS_UDP_CONFIG=str(udp_config), XRAYCTL_XRAY_BIN=str(xray))
    export = subprocess.check_output(
        ["bash", "-c", 'source "$1" && obfs_udp_write_config && dispatch subscription "$2"',
         "bash", repo / "xrayctl.sh", tag], env=env,
    )
    link = urlsplit(base64.b64decode(export).decode().strip())
    assert link.scheme == "ss" and link.hostname == LOOPBACK and link.port == port
    plugin, *options = parse_qs(link.query)["plugin"][0].split(";")
    assert plugin == "obfs-local"
    options = dict(option.split("=", 1) for option in options)
    assert options["obfs"] == "http"
    host = options["obfs-host"]
    method, password = unquote(link.username), unquote(link.password)

    def socks_inbound(name, socks_port):
        return {"tag": name, "listen": LOOPBACK, "port": socks_port, "protocol": "socks",
                "settings": {"udp": True, "ip": LOOPBACK}}

    def xray_outbound(name, keys):
        # Match the HTTP request shape produced by v2rayN's RAW template.
        return {"tag": name, "protocol": "shadowsocks", "settings": {"servers": [{
            "address": link.hostname, "port": link.port, "method": method, "password": keys,
        }]}, "streamSettings": {"network": "raw", "rawSettings": {"header": {"type": "http", "request": {
            "version": "1.1", "method": "GET", "path": ["/"], "headers": {
                "Host": [host], "User-Agent": ["curl/7.68.0"], "Accept-Encoding": ["gzip, deflate"],
                "Connection": ["keep-alive"], "Pragma": ["no-cache"],
            },
        }}}}}

    bad_password = password.split(":", 1)[0] + ":" + base64.b64encode(b"x" * 32).decode()
    xray_config = write_json(root / "xray-client.json", {
        "inbounds": [socks_inbound("valid", xray_socks), socks_inbound("invalid", bad_socks)],
        "outbounds": [xray_outbound("ss", password), xray_outbound("bad", bad_password)],
        "routing": {"rules": [{"type": "field", "inboundTag": ["invalid"], "outboundTag": "bad"}]},
    })
    subscription = root / "subscription.txt"
    subscription.write_bytes(export)
    mihomo_config = write_json(root / "mihomo-client.json", {
        "socks-port": mihomo_socks, "mode": "rule", "geo-auto-update": False,
        "proxy-providers": {"subscription": {"type": "file", "path": subscription.name, "override": {"udp": True}}},
        "proxy-groups": [{"name": "shared", "type": "select", "use": ["subscription"]}],
        "rules": ["MATCH,shared"],
    })

    with ExitStack() as stack:
        server = stack.enter_context(process(root, "ss-server", xray, "run", "-c", config))
        wait_for_tcp(backend_port, server)
        stack.enter_context(process(root, "ss-udp", xray, "run", "-c", udp_config))
        server_relay = stack.enter_context(process(
            root, "ss-relay", relay, "-s", LOOPBACK, "-p", str(port), "--backend-port", str(backend_port),
        ))
        wait_for_tcp(port, server_relay)
        xray_client = stack.enter_context(process(root, "xray-client", xray, "run", "-c", xray_config))
        wait_for_tcp(xray_socks, xray_client)
        mihomo_client = stack.enter_context(process(root, "mihomo-client", mihomo, "-d", root, "-f", mihomo_config))
        wait_for_tcp(mihomo_socks, mihomo_client)

        def fetch(socks_port):
            return subprocess.run([
                "curl", "-qfsS", "--noproxy", "", "--max-time", "5", "--socks5-hostname",
                f"{LOOPBACK}:{socks_port}", f"http://{LOOPBACK}:{http_target}/",
            ], capture_output=True)

        def stats():
            output = subprocess.check_output([xray, "api", "statsquery", "-s", f"{LOOPBACK}:{api}",
                                              "-pattern", "user>>>alice>>>traffic>>>"], timeout=3)
            return {row["name"].rsplit(">>>", 1)[-1]: int(row["value"]) for row in json.loads(output).get("stat", [])}

        counters = stats()
        for name, socks_port in (("Xray RAW HTTP", xray_socks), ("Mihomo simple-obfs HTTP", mihomo_socks)):
            result = fetch(socks_port)
            assert result.returncode == 0 and result.stdout == HTTP_PAYLOAD, (name, result.stderr)
            new_counters = stats()
            assert new_counters["uplink"] > counters.get("uplink", 0), (name, new_counters)
            assert new_counters["downlink"] >= counters.get("downlink", 0) + len(HTTP_PAYLOAD), (name, new_counters)
            counters = new_counters
        assert fetch(bad_socks).returncode != 0, "incorrect SS2022 user key was accepted"
        check_udp(xray_socks, udp_target)
        check_udp(mihomo_socks, udp_target)
    print("ok - Xray RAW HTTP and Mihomo simple-obfs TCP, UDP passthrough, SS2022 user keys and stats")


if __name__ == "__main__":
    root, repo = map(Path, sys.argv[1:])
    relay = Path(os.environ["XRAYCTL_OBFS_SERVER_BIN"])
    xray = os.environ.get("XRAYCTL_REAL_XRAY_BIN")
    mihomo = os.environ.get("XRAYCTL_REAL_MIHOMO_BIN")
    try:
        check_wire(root, relay)
        asyncio.run(check_relay_lifecycle(relay))
        if xray and mihomo:
            with target(ThreadingHTTPServer, HttpTarget) as http_target, target(UDPServer, UdpTarget) as udp_target:
                check_clients(root, repo, relay, Path(xray).resolve(), Path(mihomo).resolve(), http_target, udp_target)
        else:
            print("ok - real clients skipped (set XRAYCTL_REAL_XRAY_BIN and XRAYCTL_REAL_MIHOMO_BIN)")
    except Exception:
        for log in sorted(root.glob("*.log")):
            print(f"--- {log.name} ---\n{log.read_text(errors='replace')}", file=sys.stderr)
        raise
