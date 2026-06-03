#!/usr/bin/env python3
import json
import os
import sys
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

MODELS = [m.strip() for m in os.getenv("MOCK_OPENAI_MODELS", "gpt-4o-mini,qwen-test").split(",") if m.strip()]
API_KEY = os.getenv("MOCK_OPENAI_API_KEY", "mock-upstream-key")
LATENCY_MS = int(os.getenv("MOCK_OPENAI_LATENCY_MS", "0"))
ERROR_STATUS = int(os.getenv("MOCK_OPENAI_ERROR_STATUS", "0"))

class Handler(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def _json(self, status, payload, headers=None):
        data = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.send_header("Connection", "keep-alive")
        for k, v in (headers or {}).items():
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(data)

    def _authorized(self):
        if not API_KEY:
            return True
        auth = self.headers.get("Authorization", "")
        return auth == f"Bearer {API_KEY}" or self.headers.get("x-api-key", "") == API_KEY

    def _maybe_delay_or_error(self):
        if LATENCY_MS > 0:
            time.sleep(LATENCY_MS / 1000)
        if ERROR_STATUS > 0:
            self._json(ERROR_STATUS, {"error": {"message": "mock upstream error", "type": "mock_error"}})
            return True
        return False

    def do_GET(self):
        if self.path.rstrip("/") == "/healthz":
            self._json(200, {"ok": True})
            return
        if self.path.rstrip("/") in ("/v1/models", "/models"):
            if not self._authorized():
                self._json(401, {"error": {"message": "unauthorized", "type": "invalid_request_error"}})
                return
            if self._maybe_delay_or_error():
                return
            self._json(200, {"object": "list", "data": [{"id": m, "object": "model", "owned_by": "mock"} for m in MODELS]})
            return
        self._json(404, {"error": {"message": "not found", "type": "not_found"}})

    def do_POST(self):
        length = int(self.headers.get("Content-Length", "0") or "0")
        raw = self.rfile.read(length) if length else b"{}"
        try:
            body = json.loads(raw.decode("utf-8") or "{}")
        except Exception:
            body = {}
        if not self._authorized():
            self._json(401, {"error": {"message": "unauthorized", "type": "invalid_request_error"}})
            return
        if self._maybe_delay_or_error():
            return
        if self.path.rstrip("/") not in ("/v1/chat/completions", "/chat/completions"):
            self._json(404, {"error": {"message": "not found", "type": "not_found"}})
            return
        model = body.get("model") or (MODELS[0] if MODELS else "mock-model")
        prompt_tokens = max(1, len(json.dumps(body, ensure_ascii=False)) // 8)
        completion_tokens = int(os.getenv("MOCK_OPENAI_COMPLETION_TOKENS", "8"))
        if body.get("stream"):
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.send_header("Connection", "keep-alive")
            self.end_headers()
            chunks = [
                {"id":"chatcmpl-mock","object":"chat.completion.chunk","model":model,"choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":None}]},
                {"id":"chatcmpl-mock","object":"chat.completion.chunk","model":model,"choices":[{"index":0,"delta":{"content":"mock"},"finish_reason":None}]},
                {"id":"chatcmpl-mock","object":"chat.completion.chunk","model":model,"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":prompt_tokens,"completion_tokens":completion_tokens,"total_tokens":prompt_tokens+completion_tokens}},
            ]
            for chunk in chunks:
                self.wfile.write(("data: " + json.dumps(chunk, ensure_ascii=False) + "\n\n").encode("utf-8"))
                self.wfile.flush()
            self.wfile.write(b"data: [DONE]\n\n")
            self.wfile.flush()
            return
        self._json(200, {
            "id": "chatcmpl-mock",
            "object": "chat.completion",
            "model": model,
            "choices": [{"index": 0, "message": {"role": "assistant", "content": "mock response"}, "finish_reason": "stop"}],
            "usage": {"prompt_tokens": prompt_tokens, "completion_tokens": completion_tokens, "total_tokens": prompt_tokens + completion_tokens},
        }, {"X-Cqyd-Upstream-Request-Id": "mock-upstream-request"})

    def log_message(self, fmt, *args):
        if os.getenv("MOCK_OPENAI_QUIET", "1") not in ("1", "true", "yes"):
            super().log_message(fmt, *args)

if __name__ == "__main__":
    host = os.getenv("MOCK_OPENAI_HOST", "127.0.0.1")
    port = int(os.getenv("MOCK_OPENAI_PORT", "19080"))
    print(f"mock OpenAI upstream listening on http://{host}:{port}", file=sys.stderr)
    ThreadingHTTPServer((host, port), Handler).serve_forever()
