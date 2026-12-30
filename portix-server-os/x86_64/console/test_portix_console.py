"""Unit tests for pure-Python helpers inside portix_console.py (no GTK required)."""

from __future__ import annotations

import importlib.util
import json
import threading
import unittest
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

CONSOLE_PATH = Path(__file__).resolve().parent / "portix_console.py"
SPEC = importlib.util.spec_from_file_location("portix_console", CONSOLE_PATH)
assert SPEC and SPEC.loader
PC = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(PC)


class TestPortixConsoleHelpers(unittest.TestCase):
    def test_qr_encoder_versions_and_limit(self) -> None:
        g1, long1 = PC.encode_qr("http://192.168.1.2:8443")
        self.assertFalse(long1)
        self.assertEqual(len(g1), 25)  # V2 (23 bytes -> data cap 34)
        self.assertTrue(g1[0][0])  # Finder top-left corner dark
        self.assertTrue(g1[0][6])

        g_max, long_max = PC.encode_qr("a" * 106)
        self.assertFalse(long_max)
        self.assertEqual(len(g_max), 37)  # V5

        g_over, long_over = PC.encode_qr("a" * 107)
        self.assertTrue(long_over)
        self.assertEqual(g_over, [])

    def test_primary_url_and_ipv4(self) -> None:
        self.assertTrue(PC.is_valid_ipv4("192.168.1.2"))
        self.assertFalse(PC.is_valid_ipv4("999.1.1.1"))
        self.assertEqual(
            PC.primary_access_url({"primary_ip": "10.0.0.5", "hostname": "box"}),
            "http://10.0.0.5:8443",
        )
        self.assertEqual(
            PC.primary_access_url(
                {"access_urls": [{"primary": True, "url": "https://portix.hashir.one"}]}
            ),
            "https://portix.hashir.one",
        )

    def test_client_origin_and_error_detail(self) -> None:
        seen_origins = []

        class H(BaseHTTPRequestHandler):
            def do_POST(self) -> None:
                seen_origins.append(self.headers.get("Origin"))
                self.send_response(400)
                self.send_header("Content-Type", "application/json")
                self.end_headers()
                self.wfile.write(json.dumps({"error": "bad", "detail": "more info"}).encode())

            def log_message(self, _fmt: str, *_args: object) -> None:
                return

        srv = HTTPServer(("127.0.0.1", 0), H)
        port = srv.server_address[1]
        t = threading.Thread(target=srv.serve_forever, daemon=True)
        t.start()
        try:
            client = PC.PortixClient(f"http://127.0.0.1:{port}")
            with self.assertRaises(PC.APIError) as ctx:
                client.post("/api/test", {"a": 1})
            self.assertEqual(ctx.exception.status, 400)
            self.assertIn("bad (more info)", str(ctx.exception))
            self.assertEqual(seen_origins, [f"http://127.0.0.1:{port}"])
        finally:
            srv.shutdown()
            srv.server_close()


if __name__ == "__main__":
    unittest.main()
