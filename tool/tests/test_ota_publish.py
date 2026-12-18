import sys
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

import pytest

sys.path.insert(0, str(Path(__file__).parent.parent))
import ota_publish  # noqa: E402


@pytest.fixture
def bridge():
    """A fake admin API: records (path, Authorization, body); paths containing 'fail' get HTTP 400."""
    seen = []

    class Handler(BaseHTTPRequestHandler):
        def do_PUT(self):
            body = self.rfile.read(int(self.headers["Content-Length"]))
            seen.append((self.path, self.headers["Authorization"], body))
            self.send_response(400 if "fail" in self.path else 200)
            self.end_headers()
            self.wfile.write(b"answer\n")

        def log_message(self, *args):
            pass

    srv = HTTPServer(("127.0.0.1", 0), Handler)
    threading.Thread(target=srv.serve_forever, daemon=True).start()
    yield f"http://127.0.0.1:{srv.server_port}", seen
    srv.shutdown()


def test_release_then_canary_rollout(bridge):
    url, seen = bridge
    assert ota_publish.release(url, "s3cret", "261219-1200", b"img") == "answer\n"
    assert ota_publish.rollout(url, "s3cret", [247]) == "answer\n"
    assert seen == [("/admin/release?version=261219-1200", "Bearer s3cret", b"img"),
                    ("/admin/rollout", "Bearer s3cret", b'{"rooms": [247]}')]


def test_rollout_all_and_trailing_slash(bridge):
    url, seen = bridge
    ota_publish.rollout(url + "/", "t", "all")
    assert seen == [("/admin/rollout", "Bearer t", b'{"rooms": "all"}')]


def test_refusal_exits_with_the_answer_but_never_the_token(bridge):
    url, _ = bridge
    with pytest.raises(SystemExit) as e:
        ota_publish.release(url, "s3cret", "fail", b"img")
    assert "HTTP 400" in str(e.value) and "answer" in str(e.value) and "s3cret" not in str(e.value)


def test_unreachable_bridge_exits():
    with pytest.raises(SystemExit, match="not reachable"):
        ota_publish.rollout("http://127.0.0.1:9", "t", "all")
