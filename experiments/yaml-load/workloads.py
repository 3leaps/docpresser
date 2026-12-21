"""Deterministic single-document loads and independent expected value trees."""

import hashlib
import json

MIB = 1 << 20
SHAPES = ("k8s", "openapi", "wide")
SIZES = (1, 4, 8)


def fingerprint(value):
    normalized = json.dumps(
        value, sort_keys=True, separators=(",", ":"), ensure_ascii=False
    )
    return hashlib.sha256(normalized.encode()).hexdigest()


def record(shape, i):
    name = f"service-{i:06d}"
    if shape == "k8s":
        return {
            "apiVersion": "apps/v1",
            "kind": "Deployment",
            "metadata": {
                "name": name,
                "labels": {"app": name, "tier": "frontend"},
                "annotations": {
                    "deployment.example/history": "; ".join(
                        f"revision {n} deployed {name} in region {n % 4} by rollout controller"
                        for n in range(20)
                    )
                },
            },
            "spec": {
                "replicas": i % 6 + 1,
                "template": {
                    "spec": {
                        "containers": [
                            {
                                "name": name,
                                "image": f"registry.example/app/{name}:v2",
                                "ports": [{"containerPort": 8080}],
                                "readinessProbe": {
                                    "httpGet": {"path": "/ready", "port": 8080}
                                },
                            }
                        ]
                    }
                },
            },
        }
    if shape == "openapi":
        return {
            "get": {
                "operationId": f"fetch-{name}",
                "description": "\n".join(
                    f"Section {n} describes the response for {name} and the retry policy for unavailable replicas."
                    for n in range(14)
                ),
                "parameters": [
                    {
                        "name": "limit",
                        "in": "query",
                        "required": False,
                        "schema": {"type": "integer", "minimum": 1},
                    }
                ],
                "responses": {
                    "200": {
                        "description": "Success",
                        "content": {
                            "application/json": {
                                "schema": {
                                    "type": "object",
                                    "properties": {
                                        "items": {
                                            "type": "array",
                                            "items": {
                                                "type": "string",
                                                "maxLength": 256,
                                            },
                                        },
                                    },
                                }
                            }
                        },
                    }
                },
            },
        }
    if i % 4 == 0:
        return i
    if i % 4 == 1:
        return bool(i % 8 == 1)
    return ",".join(f"https://{name}.zone-{n}.example/api/v2" for n in range(7))


def emit(value, indent=0):
    """Emit only the fixture subset. Quote keys and strings to avoid implicit typing."""
    pad = " " * indent
    pairs = (
        ((json.dumps(k) + ":", v) for k, v in value.items())
        if isinstance(value, dict)
        else (("-", v) for v in value)
    )
    for key, v in pairs:
        prefix = pad + key
        if isinstance(v, (dict, list)):
            yield prefix + "\n"
            yield from emit(v, indent + 2)
        elif isinstance(v, str) and "\n" in v:
            yield prefix + " |-\n"
            for line in v.splitlines():
                yield pad + "  " + line + "\n"
        else:
            yield prefix + " " + json.dumps(v) + "\n"


def generate(shape, mib):
    if shape not in SHAPES or mib not in SIZES:
        raise ValueError("unsupported workload")
    size = mib * MIB
    data = bytearray(b'"paths":\n' if shape == "openapi" else b"")
    items = [] if shape == "k8s" else {}
    i = 0
    while True:
        v = record(shape, i)
        key = f"/v1/items/{i:06d}" if shape == "openapi" else f"setting_{i:06d}"
        fragment = "".join(
            emit([v] if shape == "k8s" else {key: v}, 2 if shape == "openapi" else 0)
        ).encode()
        if len(data) + len(fragment) > size - 2:
            break
        data.extend(fragment)
        if shape == "k8s":
            items.append(v)
        else:
            items[key] = v
        i += 1
    # Only the last partial record is padding. The comment is outside the value.
    data.extend(b"#" + b"." * (size - len(data) - 2) + b"\n")
    expected = {"paths": items} if shape == "openapi" else items
    return bytes(data), fingerprint(expected), i
