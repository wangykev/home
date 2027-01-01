"""Synthetic Voice transport and slow-consumer checks. No Pi or microphone."""

import asyncio
import json
from types import SimpleNamespace
from unittest.mock import Mock

import pytest

import core_link as wire
import session


def test_loopback_and_token(monkeypatch):
    monkeypatch.delenv("VENUS_CORE_WS", raising=False)
    monkeypatch.delenv("VENUS_VOICE_TOKEN", raising=False)
    with pytest.raises(ValueError):
        wire.credentials()
    monkeypatch.setenv("VENUS_VOICE_TOKEN", "a" * 64)
    assert wire.credentials()[0] == "ws://127.0.0.1:18100/ws/voice"
    for bad in ("ws://example.com:18100", "ws://127.0.0.1:99999", "ws://127.0.0.1:80@x"):
        monkeypatch.setenv("VENUS_CORE_WS", bad + "/ws/voice")
        with pytest.raises(ValueError):
            wire.credentials()


def test_no_capture_if_missing_token(cli, monkeypatch, capsys):
    monkeypatch.delenv("VENUS_CORE_WS", raising=False)
    monkeypatch.delenv("VENUS_VOICE_TOKEN", raising=False)
    monkeypatch.setattr(session, "capture", lambda *args, **kwargs: pytest.fail("opened mic"))
    monkeypatch.setattr(session, "load_model", Mock(return_value=Mock()))
    monkeypatch.setattr(session, "Detector", Mock(return_value=Mock(threshold=.95)))
    with pytest.raises(SystemExit):
        cli(session, "--core", "--seconds", "1")
    assert "VENUS_VOICE_TOKEN" in capsys.readouterr().err


def test_cancel_drops_queued_pcm_and_ignores_late_replies():
    ch = wire.Channel()
    ch.send("one", "wake", reason="wake_word")
    ch.start("one", "wake_word")
    ch.send("one", bytes(1600))
    ch.send("one", "cancel", reason="stop")
    assert [json.loads(ch.take())["type"] for _ in range(2)] == ["wake", "cancel"]
    assert ch.take() is None
    ch.send("two", "wake", reason="follow_up")
    ch.receive('{"type":"done","session_id":"one","audio_bytes":1600}')
    assert ch.result("two") is None
    with pytest.raises(ValueError):
        ch.receive(b"unexpected binary")


def test_slow_consumer_discards_queue(monkeypatch):
    channel = wire.Channel()
    for _ in range(wire.MAX_PENDING):
        channel.send("one", bytes(wire.BATCH))
    assert not channel.failed
    channel.send("one", bytes(wire.BATCH))
    assert channel.failed and not channel.pending
    with pytest.raises(ConnectionError):
        channel.take()
    channel = wire.Channel()
    channel.send("one", bytes(wire.BATCH))
    monkeypatch.setattr(wire, "monotonic", lambda: float("inf"))
    with pytest.raises(TimeoutError):
        channel.take()


def test_reconnect_check_rejects_unrelated_network_loss(monkeypatch):
    link = SimpleNamespace(channel=wire.Channel())

    def disconnect_after_probe(_):
        if link.channel.take():
            link.channel.drop(1006)
            link.channel = wire.Channel()

    monkeypatch.setattr(wire, "sleep", disconnect_after_probe)
    with pytest.raises(RuntimeError, match="Unexpected disconnect"):
        wire.check_reconnect(link)


def test_worker_reconnects_with_new_handshake_and_no_replay(monkeypatch):
    monkeypatch.setattr(wire, "credentials", lambda: ("ws://127.0.0.1:18100/ws/voice", "a"*64))
    link = wire.Link()
    sent, old = [], []

    class Socket:
        close_code = None

        async def __aenter__(self):
            sent.append([])
            return self

        async def __aexit__(self, *args):
            pass

        async def send(self, data):
            sent[-1].append(data)

        async def recv(self):
            if link.channel is None:
                return json.dumps(wire.READY)
            if len(sent) == 1:
                old.append(link.channel)
                link.channel.send("lost", bytes(1600))
                raise ConnectionError
            link.stop.set()
            raise TimeoutError

    monkeypatch.setattr(wire, "LocalSocket", lambda *a, **kw: Socket())
    monkeypatch.setattr(wire.random, "uniform", lambda *_: 0)
    asyncio.run(asyncio.wait_for(link.run(), 2))
    assert old[0].failed and not old[0].pending
    assert [[json.loads(msg) for msg in attempt] for attempt in sent] == [[wire.HELLO]] * 2


def test_always_on_link_waits_for_core_and_its_voice(monkeypatch, capsys):
    monkeypatch.setattr(wire, "credentials", lambda: ("ws://127.0.0.1:18100/ws/voice", "a"*64))
    link = wire.Link("gemini", spoken=True, keep=True)
    # Core is away twice, then has no keys, then restarts with them.
    replies = [None, None, ["text"], ["text", "tts", "listen"]]
    hellos, spoken = [], []

    class Socket:
        close_code = None

        async def __aenter__(self):
            self.capabilities = replies.pop(0)
            if self.capabilities is None:
                raise ConnectionRefusedError
            return self

        async def __aexit__(self, *args):
            pass

        async def send(self, data):
            hellos.append(json.loads(data)["capabilities"])

        async def recv(self):
            if link.channel is None:
                return json.dumps({"type": "ready", "version": 1, "capabilities": self.capabilities})
            spoken.append(link.spoken)
            assert link.channel.listens == link.spoken
            if replies:
                raise ConnectionError
            link.stop.set()
            raise TimeoutError

    monkeypatch.setattr(wire, "LocalSocket", lambda *a, **kw: Socket())
    monkeypatch.setattr(wire.random, "uniform", lambda *_: 0)
    asyncio.run(asyncio.wait_for(link.run(), 2))
    assert hellos == [["text", "tts", "listen"]] * 2 and spoken == [False, True]
    assert capsys.readouterr().out.count("ConnectionRefusedError") == 1


def test_reset_drops_the_queue_but_not_a_finished_answer():
    channel = wire.Channel()
    channel.send("1", "heard")
    channel.send("1", "played", times={"word": 5})
    channel.send(None, "reset")
    assert [json.loads(channel.take())["type"] for _ in range(2)] == ["played", "reset"]
    assert channel.take() is None
