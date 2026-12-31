"""Both services faked on loopback. No keys, network or cost."""

import base64
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
from pathlib import Path
import sys
import threading

import pytest
from websockets.sync.server import serve

sys.path.insert(0, str(Path(__file__).resolve().parent))
import audition  # noqa: E402


@pytest.fixture
def fish_server(monkeypatch):
    seen = []

    class Handler(BaseHTTPRequestHandler):
        def do_POST(self):
            body = json.loads(self.rfile.read(int(self.headers["Content-Length"])))
            seen.append((self.path, self.headers["Authorization"], self.headers["model"], body))
            ok = self.headers["Authorization"] == "Bearer good"
            self.send_response(200 if ok else 401)
            self.end_headers()
            self.wfile.write(b"fish-mp3" if ok else b'{"message":"Invalid Token"}')

        def log_message(self, *args):
            pass

    server = HTTPServer(("127.0.0.1", 0), Handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    monkeypatch.setattr(audition, "FISH", f"http://127.0.0.1:{server.server_port}")
    yield seen
    server.shutdown()
    server.server_close()


@pytest.fixture
def eleven_server(monkeypatch):
    seen = []

    def handler(ws):
        seen.append((ws.request.path, ws.request.headers["xi-api-key"]))
        if ws.request.headers["xi-api-key"] != "good":
            ws.send(json.dumps({"error": "authentication_required", "message": "Bad key", "code": 1008}))
            return
        for _ in range(3):
            seen.append(json.loads(ws.recv()))
        for part in (b"eleven-", b"mp3"):
            ws.send(json.dumps({"audio": base64.b64encode(part).decode()}))
        ws.send(json.dumps({"is_final_audio_for_turn": True}))
        ws.send(json.dumps({"is_final": True}))

    with serve(handler, "127.0.0.1", 0) as server:
        threading.Thread(target=server.serve_forever, daemon=True).start()
        monkeypatch.setattr(audition, "ELEVEN_WS", f"ws://127.0.0.1:{server.socket.getsockname()[1]}/x")
        yield seen
        server.shutdown()


def test_fish(fish_server):
    audio, first = audition.fish("good", "Hi", "v1", "s3-pro-free")
    assert audio == b"fish-mp3" and first > 0
    assert fish_server == [("/v1/tts", "Bearer good", "s3-pro-free",
                            {"text": "Hi", "reference_id": "v1", "format": "mp3"})]
    with pytest.raises(audition.SpeechError, match="401.*Invalid Token"):
        audition.fish("bad", "Hi", "v1", "s3-pro-free")


def test_eleven(eleven_server):
    audio, first = audition.eleven("good", "Hi", "v2", "eleven_v4_turbo")
    assert audio == b"eleven-mp3" and first > 0
    assert "model_id=eleven_v4_turbo" in eleven_server[0][0]
    assert eleven_server[1:] == [{"voices": ["v2"]},
                                 {"inputs": [{"text": "Hi", "voice_id": "v2", "new_turn": False}]},
                                 {"close_socket": True}]
    with pytest.raises(audition.SpeechError, match="authentication_required"):
        audition.eleven("bad", "Hi", "v2", "eleven_v4_turbo")


@pytest.mark.parametrize("eleven_key, clips, code", [("good", 10, 0), ("bad", 5, 1)])
def test_whole_run(fish_server, eleven_server, monkeypatch, tmp_path, eleven_key, clips, code):
    (tmp_path / "fish.key").write_text("good\n")
    (tmp_path / "elevenlabs.key").write_text(eleven_key)
    monkeypatch.setattr(audition, "KEYS", tmp_path)
    monkeypatch.setattr(audition, "HERE", tmp_path)
    monkeypatch.setattr(audition.webbrowser, "open", lambda url: None)
    monkeypatch.setattr(sys, "argv", ["audition.py"])
    assert audition.main() == code
    assert len(list(tmp_path.glob("recordings/*/*.mp3"))) == clips
    text = next(tmp_path.glob("recordings/*/index.html")).read_text(encoding="utf-8")
    assert text.count("<audio") == clips and "good" not in text.replace("goods", "")


def test_several_fish_voices(fish_server, monkeypatch, tmp_path):
    for name in ("fish", "elevenlabs"):
        (tmp_path / f"{name}.key").write_text("good")
    monkeypatch.setattr(audition, "KEYS", tmp_path)
    monkeypatch.setattr(audition, "HERE", tmp_path)
    monkeypatch.setattr(audition.webbrowser, "open", lambda url: None)
    monkeypatch.setattr(sys, "argv", ["audition.py", "--fish-voice", "Ann=v1", "v2", "Cy=v3", "--answers", "2", "5"])
    assert audition.main() == 0
    assert sorted(body["reference_id"] for *_, body in fish_server) == ["v1", "v1", "v2", "v2", "v3", "v3"]
    assert len(list(tmp_path.glob("recordings/*/*.mp3"))) == 6
    text = next(tmp_path.glob("recordings/*/index.html")).read_text(encoding="utf-8")
    assert "Fish Audio Ann" in text and "<b>C</b>" in text and "ElevenLabs" not in text


def test_several_eleven_voices(eleven_server, monkeypatch, tmp_path):
    for name in ("fish", "elevenlabs"):
        (tmp_path / f"{name}.key").write_text("good")
    monkeypatch.setattr(audition, "KEYS", tmp_path)
    monkeypatch.setattr(audition, "HERE", tmp_path)
    monkeypatch.setattr(audition.webbrowser, "open", lambda url: None)
    monkeypatch.setattr(sys, "argv", ["audition.py", "--eleven-voice", "Ann=v1", "Bo=v2", "--answers", "5"])
    assert audition.main() == 0
    text = next(tmp_path.glob("recordings/*/index.html")).read_text(encoding="utf-8")
    assert text.count("<audio") == 2 and "ElevenLabs Bo" in text and "Fish" not in text


def test_key_file(monkeypatch, tmp_path):
    monkeypatch.setattr(audition, "KEYS", tmp_path)
    assert audition.read_key("fish") is None
    (tmp_path / "fish.key").write_text("two words")
    with pytest.raises(audition.SpeechError):
        audition.read_key("fish")
