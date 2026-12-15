import json
import socket


def pfconfig_request(
    payload, host="containers-gateway.internal", port=44444, timeout=5.0
):
    sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
    address = (host, port)
    with sock:
        sock.settimeout(timeout)
        sock.connect(address)
        payload = json.dumps(payload).encode("utf-8")
        sock.sendall(payload)
        chunks = []
        while True:
            chunk = sock.recv(65536)
            if not chunk:
                break
            chunks.append(chunk)
    data = b"".join(chunks)
    if not data:
        raise ConnectionError("pfconfig-go closed the connection without a response")
    if data[:4] != b"V/a*":
        return data[:4]
    return json.loads(data[4:])


data = pfconfig_request(
    {
        "method": "hash_element",
        "key": "config::FloatingDevices",
        "encoding": "json",
    }
)
print(data)
