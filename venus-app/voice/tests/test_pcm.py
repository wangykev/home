"""Recording-free example of one 50 ms Voice upload."""

from main import WINDOW


def test_synthetic_pcm_batch():
    # Include both signed limits and a sample with distinct high and low bytes.
    samples = (-32768, -1, 0, 0x1234, 32767) * 32
    window = WINDOW.pack(*samples)
    assert window[:10] == bytes.fromhex("00 80 ff ff 00 00 34 12 ff 7f")
    assert len(window) == 320
    assert len(window * 5) == 1600
