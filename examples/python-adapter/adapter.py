#!/usr/bin/env python3
"""A small OpenAI-compatible server that lets a node use a model written in Python.

It needs only Python's own library. Replace HashingEmbeddings with a class that calls your own model, start the server on
the node and tell the agent about it in agent.yaml:

    providers:
      - id: python
        type: openai
        url: http://127.0.0.1:8090/v1
        models:
          - name: hashing-embeddings
            capabilities: [embed]

The server listens on this computer only. It has no login, so do not give it another address.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import math
import re
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MAX_BODY = 32 * 1024 * 1024


class HashingEmbeddings:
    """Vectors from the words themselves: texts with the same words are near each other.

    This is an ordinary calculation, not a neural network: it does not know that "car" and "vehicle" mean the same.
    """

    name = "hashing-embeddings"
    dimensions = 256

    def embed(self, texts: list[str]) -> list[list[float]]:
        return [self._vector(text) for text in texts]

    def _vector(self, text: str) -> list[float]:
        vector = [0.0] * self.dimensions
        for word in re.findall(r"\w+", text.lower()):
            digest = hashlib.sha256(word.encode()).digest()
            index = int.from_bytes(digest[:4], "big") % self.dimensions
            vector[index] += 1.0 if digest[4] & 1 else -1.0
        length = math.sqrt(sum(x * x for x in vector)) or 1.0
        return [x / length for x in vector]


# A model has a name and embed(texts), generate(messages, options), or both.
MODELS = [HashingEmbeddings()]


class BadRequest(Exception):
    """The request is wrong; the message goes to the caller."""


def find(name: object, method: str):
    for model in MODELS:
        if model.name == name and hasattr(model, method):
            return model
    raise BadRequest(f"no model named {name!r} can {method}")


def models(_: dict) -> dict:
    return {"object": "list", "data": [{"id": m.name, "object": "model", "owned_by": "local"} for m in MODELS]}


def embeddings(body: dict) -> dict:
    texts = body.get("input")
    if isinstance(texts, str):
        texts = [texts]
    if not isinstance(texts, list) or not texts or not all(isinstance(t, str) for t in texts):
        raise BadRequest("input must be a text or a list of texts")
    model = find(body.get("model"), "embed")
    words = sum(len(t.split()) for t in texts)
    return {
        "object": "list",
        "model": model.name,
        "data": [{"object": "embedding", "index": i, "embedding": v} for i, v in enumerate(model.embed(texts))],
        "usage": {"prompt_tokens": words, "total_tokens": words},
    }


def chat(body: dict) -> dict:
    messages = body.get("messages")
    if not isinstance(messages, list) or not messages:
        raise BadRequest("messages are missing")
    model = find(body.get("model"), "generate")
    options = {k: body[k] for k in ("temperature", "max_completion_tokens", "response_format") if k in body}
    message = {"role": "assistant", "content": model.generate(messages, options)}
    return {
        "object": "chat.completion",
        "model": model.name,
        "choices": [{"index": 0, "message": message, "finish_reason": "stop"}],
        "usage": {"prompt_tokens": 0, "completion_tokens": 0, "total_tokens": 0},
    }


ROUTES = {("GET", "/v1/models"): models, ("POST", "/v1/embeddings"): embeddings, ("POST", "/v1/chat/completions"): chat}


class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    timeout = 60

    def do_GET(self) -> None:
        self._handle()

    def do_POST(self) -> None:
        self._handle()

    def _handle(self) -> None:
        route = ROUTES.get((self.command, self.path))
        try:
            if route is None:
                self._send(404, {"error": {"message": "unknown path"}})
                return
            self._send(200, route(self._body()))
        except BadRequest as error:
            self._send(400, {"error": {"message": str(error)}})
        except Exception as error:  # the model's own errors: the node tries again elsewhere
            self.log_error("%s", type(error).__name__)
            self._send(500, {"error": {"message": "the model failed"}})

    def _body(self) -> dict:
        try:
            size = int(self.headers.get("Content-Length") or 0)
        except ValueError:
            size = -1
        if not 0 <= size <= MAX_BODY:
            self.close_connection = True
            raise BadRequest("the request is too large")
        if size == 0:
            return {}
        try:
            body = json.loads(self.rfile.read(size))
        except ValueError:
            raise BadRequest("the request is not JSON") from None
        if not isinstance(body, dict):
            raise BadRequest("the request must be an object")
        return body

    def _send(self, status: int, answer: dict) -> None:
        raw = json.dumps(answer).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def log_request(self, code="-", size="-") -> None:
        """Requests are not logged: they can contain private texts."""


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--port", type=int, default=8090)
    server = ThreadingHTTPServer(("127.0.0.1", parser.parse_args().port), Handler)
    print(f"http://127.0.0.1:{server.server_port}/v1", flush=True)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    main()
