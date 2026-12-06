#!/usr/bin/python3 -I
# xrayctl HTTP obfuscation relay

import argparse
import asyncio
import base64
import hashlib
import ipaddress
import re
import socket


HEADER_END = b"\r\n\r\n"
HEADER_LIMIT = 8192
CHUNK_SIZE = 65536
HALF_CLOSE_IDLE_TIMEOUT = 60
WRITE_STALL_TIMEOUT = 60
CLOSE_TIMEOUT = 5
HTTP_TOKEN = rb"[!#$%&'*+\-.^_`|~0-9A-Za-z]+"
REQUEST_LINE = re.compile(HTTP_TOKEN + rb" /[!-~]* HTTP/1\.[01]")
HEADER_LINE = re.compile(HTTP_TOKEN + rb":[\t\x20-\x7e\x80-\xff]*")
WEBSOCKET_GUID = b"258EAFA5-E914-47DA-95CA-C5AB0DC85B11"


def response_header(request):
    request_line, *fields = request[:-len(HEADER_END)].split(b"\r\n")
    if not REQUEST_LINE.fullmatch(request_line):
        raise ValueError("invalid HTTP request line")

    upgrades = []
    websocket_key = b""
    for field in fields:
        if not HEADER_LINE.fullmatch(field):
            raise ValueError("invalid HTTP header field")
        name, value = field.split(b":", 1)
        name = name.lower()
        if name == b"upgrade":
            upgrades.extend(token.strip().lower() for token in value.split(b","))
        elif name == b"sec-websocket-key":
            websocket_key = value.strip()

    if b"websocket" not in upgrades:
        return b"HTTP/1.1 200 OK\r\nContent-Type: application/octet-stream\r\n\r\n"

    response = b"HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"
    if websocket_key:
        digest = hashlib.sha1(websocket_key + WEBSOCKET_GUID).digest()
        response += b"Sec-WebSocket-Accept: " + base64.b64encode(digest) + b"\r\n"
    return response + b"\r\n"


async def copy_stream(reader, writer, record_progress, prefix=b""):
    while True:
        chunk = await reader.read(CHUNK_SIZE)
        if not chunk:
            writer.write_eof()
            await asyncio.wait_for(writer.drain(), WRITE_STALL_TIMEOUT)
            return
        # Mihomo expects the response header in its first read. Send it with
        # the first encrypted bytes, after the backend has replied.
        writer.write(prefix + chunk if prefix else chunk)
        prefix = b""
        if writer.transport.get_write_buffer_size():
            await asyncio.wait_for(writer.drain(), WRITE_STALL_TIMEOUT)
        else:
            await writer.drain()
        record_progress()


async def relay_streams(client_reader, client_writer, backend_reader, backend_writer, response):
    loop = asyncio.get_running_loop()
    last_progress = None

    def record_progress():
        nonlocal last_progress
        if last_progress is not None:
            last_progress = loop.time()

    pumps = (
        asyncio.create_task(copy_stream(client_reader, backend_writer, record_progress)),
        asyncio.create_task(copy_stream(backend_reader, client_writer, record_progress, response)),
    )
    try:
        done, pending = await asyncio.wait(pumps, return_when=asyncio.FIRST_COMPLETED)
        for pump in done:
            pump.result()

        # The first EOF was forwarded. The remaining direction can still carry a response.
        last_progress = loop.time()
        while pending:
            remaining = HALF_CLOSE_IDLE_TIMEOUT - (loop.time() - last_progress)
            if remaining <= 0:
                return
            done, pending = await asyncio.wait(pending, timeout=remaining)
            for pump in done:
                pump.result()
    finally:
        for pump in pumps:
            pump.cancel()
        await asyncio.gather(*pumps, return_exceptions=True)


async def close_writer(writer):
    writer.close()
    try:
        await asyncio.wait_for(writer.wait_closed(), CLOSE_TIMEOUT)
    except (OSError, asyncio.TimeoutError):
        writer.transport.abort()
    except asyncio.CancelledError:
        writer.transport.abort()
        raise


async def handle_client(client_reader, client_writer, backend_port):
    backend_writer = None
    try:
        request = await asyncio.wait_for(client_reader.readuntil(HEADER_END), 10)
        if len(request) > HEADER_LIMIT:
            return
        response = response_header(request)
        backend_reader, backend_writer = await asyncio.wait_for(
            asyncio.open_connection("127.0.0.1", backend_port), 5
        )
        # readuntil has left any payload already received in the stream buffer.
        # Content-Length and Transfer-Encoding describe camouflage only.
        await relay_streams(client_reader, client_writer, backend_reader, backend_writer, response)
    except (OSError, EOFError, asyncio.LimitOverrunError, asyncio.TimeoutError, ValueError):
        pass
    finally:
        await asyncio.gather(*(
            close_writer(writer) for writer in (client_writer, backend_writer) if writer is not None
        ))


async def serve(listen, port, backend_port):
    address = ipaddress.ip_address(listen or "::")
    family = socket.AF_INET6 if address.version == 6 else socket.AF_INET
    with socket.socket(family, socket.SOCK_STREAM) as listener:
        listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        if family == socket.AF_INET6:
            listener.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, int(listen is not None))
        listener.bind((str(address), port))
        server = await asyncio.start_server(
            lambda reader, writer: handle_client(reader, writer, backend_port),
            sock=listener, limit=HEADER_LIMIT,
        )
        async with server:
            await server.serve_forever()


def port_number(value):
    port = int(value)
    if not 1 <= port <= 65535:
        raise argparse.ArgumentTypeError("port must be between 1 and 65535")
    return port


def main():
    parser = argparse.ArgumentParser(description="Relay HTTP-obfuscated TCP to local SS2022")
    parser.add_argument("-s", "--listen", help="bind IP (defaults to dual-stack)")
    parser.add_argument("-p", "--port", type=port_number, required=True)
    parser.add_argument("--backend-port", type=port_number, required=True)
    args = parser.parse_args()
    try:
        asyncio.run(serve(args.listen, args.port, args.backend_port))
    except (OSError, ValueError) as exc:
        parser.exit(1, f"xrayctl-obfs: {exc}\n")


if __name__ == "__main__":
    main()
