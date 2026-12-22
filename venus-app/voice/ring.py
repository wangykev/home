"""Opt-in ReSpeaker XVF3800 ring controls. Neither diagnostic opens the mic."""

import argparse
from contextlib import contextmanager
from errno import EACCES
from math import cos, pi
from pathlib import Path
import sys
from threading import Condition, Thread
from time import monotonic, sleep

import yaml

from meter import swatch
from voice_config import COLORS, default_config, settings

# Seeed xvf_host.py, resource 20. Leave audio interfaces and DSP settings alone.
LED_EFFECT, LED_COLOR = 12, 16
OFF, SOLID = 0, 3
EFFECT_NAMES = ("off", "breathing", "rainbow", "solid", "direction", "ring")
TIMEOUT_MS = 250
FRAME_SECONDS = 0.020
BLEND_SECONDS = 0.150
BREATHING = ("thinking", "speaking")


@contextmanager
def device():
    import usb.core
    import usb.util

    try:
        matches = list(usb.core.find(find_all=True, idVendor=0x2886, idProduct=0x001A))
    except usb.core.NoBackendError as error:
        raise RuntimeError("PyUSB needs libusb-1.0 on the Pi") from error
    if len(matches) != 1:
        raise RuntimeError(f"Expected one ReSpeaker 2886:001a, found {len(matches)}")
    dev = matches[0]
    try:
        yield dev
    except usb.core.USBError as error:
        if error.errno == EACCES or error.backend_error_code == -3:
            path = f"/dev/bus/usb/{dev.bus:03d}/{dev.address:03d}"
            raise RuntimeError(f"USB access denied. Check permissions with ls -l {path}") from error
        raise
    finally:
        usb.util.dispose_resources(dev)


def read(dev, command, size):
    # Firmware prefixes the little-endian value with a status byte.
    for _ in range(5):
        data = dev.ctrl_transfer(0xC0, 0, command | 0x80, 20, size + 1, TIMEOUT_MS)
        if data and data[0] == 64:  # Servicer busy
            sleep(0.01)
            continue
        if len(data) != size + 1 or data[0] != 0:
            raise RuntimeError(f"Invalid LED response for command {command}: {bytes(data).hex()}")
        return int.from_bytes(data[1:], "little")
    raise RuntimeError("ReSpeaker LED controller stayed busy")


def write(dev, command, value):
    payload = value.to_bytes(4 if command == LED_COLOR else 1, "little")
    if dev.ctrl_transfer(0x40, 0, command, 20, payload, TIMEOUT_MS) != len(payload):
        raise RuntimeError(f"Incomplete LED write for command {command}")


def snapshot(dev):
    return read(dev, LED_EFFECT, 1), read(dev, LED_COLOR, 4)


@contextmanager
def control(dev):
    # Require a complete snapshot before changing either setting.
    effect, color = snapshot(dev)
    if effect >= len(EFFECT_NAMES):
        raise RuntimeError(f"Unknown LED effect {effect}. Leaving ring alone.")
    try:
        yield
    finally:
        try:
            write(dev, LED_COLOR, color)
        finally:
            write(dev, LED_EFFECT, effect)
        if snapshot(dev) != (effect, color):
            raise RuntimeError("Could not verify restoration of previous LED settings")
        print("Previous LED settings restored", flush=True)


class Ring:
    """One continuous brightness curve across thinking and speaking."""

    def __init__(self, dev, config):
        self.dev = dev
        self.colors = {k: bytes.fromhex(v[1:]) for k, v in config["colors"].items()}
        self.period = config["breath_ms"] / 1000
        self.minimum = config["breath_min_percent"] / 100
        self.state = self.effect = None
        self.rgb = bytes(3)
        self.started = None

    def render(self, state):
        """Draw the current frame. Return a delay, or None to sleep until a state change."""
        now = monotonic()
        target = self.colors[state]
        effect = SOLID if any(target) else OFF
        if self.state != state:
            self.source = self.rgb
            self.changed = now
            self.blend = (self.effect == SOLID and effect == SOLID and
                          (state in BREATHING or (self.state in BREATHING and state == "follow_up")))
            self.state = state

        # Use elapsed time so slow USB writes skip frames instead of replaying them.
        breathing = state in BREATHING and effect == SOLID and self.minimum < 1
        level = 1.0
        if breathing:
            if self.started is None:
                self.started = now
            phase = (now - self.started) / self.period
            level = self.minimum + (1 - self.minimum) * (1 + cos(2 * pi * phase)) / 2
        else:
            self.started = None

        blending = self.blend and now - self.changed < BLEND_SECONDS
        if effect == SOLID:
            # Keep even a very dark custom color visible at the bottom of the curve.
            level = max(level, 1 / max(target))
            mix = (1 - cos(pi * (now - self.changed) / BLEND_SECONDS)) / 2 if blending else 1
            rgb = bytes(round(a + (b * level - a) * mix) for a, b in zip(self.source, target))
            if self.effect != SOLID or rgb != self.rgb:
                write(self.dev, LED_COLOR, int.from_bytes(rgb, "big"))
                self.rgb = rgb
        if effect != self.effect:
            write(self.dev, LED_EFFECT, effect)
            self.effect = effect
        if breathing or blending:
            return max(0, now + FRAME_SECONDS - monotonic())
        return None


@contextmanager
def session_ring(config):
    """Keep just the latest pending state. USB transfers never hold the lock."""
    changed = Condition()
    pending = None

    def submit(state):
        nonlocal pending
        with changed:
            pending = state
            changed.notify()

    def worker():
        nonlocal pending
        state, delay = "idle", None
        while True:
            with changed:
                if changed.wait_for(lambda: pending is not None, timeout=delay):
                    state, pending = pending, None
            if state == "stop":
                return
            try:
                delay = ring.render(state)
            except (OSError, RuntimeError) as error:
                print(f"Ring unavailable, continuing in terminal only: {error}", file=sys.stderr)
                return

    with device() as dev, control(dev):
        ring = Ring(dev, config)
        ring.render("idle")  # Verify write access before starting ALSA.
        thread = Thread(target=worker, name="venus-ring")
        thread.start()
        try:
            yield submit
        finally:
            submit("stop")
            thread.join()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    action = parser.add_mutually_exclusive_group(required=True)
    action.add_argument("--probe", action="store_true", help="read current LED settings only")
    action.add_argument("--demo", action="store_true", help="show the YAML colors for 2s each")
    parser.add_argument("--config", type=Path, default=default_config())
    args = parser.parse_args()
    try:
        if args.probe:
            with device() as dev:
                effect, color = snapshot(dev)
                name = EFFECT_NAMES[effect] if effect < len(EFFECT_NAMES) else "unknown"
                print(f"ReSpeaker 2886:001a | effect={effect} ({name}) color=#{color:06X} | read only")
            return 0
        config = settings(args.config)["ring"]
        colors = config["colors"]
        print("Ring demo | mic off | Ctrl+C to restore previous settings")
        with device() as dev, control(dev):
            ring = Ring(dev, config)
            for step, state in enumerate(COLORS, start=1):
                end = monotonic() + 2
                delay = ring.render(state)
                label = "breathing" if ring.started is not None else EFFECT_NAMES[ring.effect]
                print(f"  {step}/{len(COLORS)}  {swatch(colors[state])}{state:10} "
                      f"{colors[state]}  {label}", flush=True)
                while (remaining := end - monotonic()) > 0:
                    if delay is None or delay >= remaining:
                        sleep(remaining)
                        break
                    sleep(delay)
                    delay = ring.render(state)
                actual, rgb = snapshot(dev)
                if actual != ring.effect or (actual != OFF and rgb != int.from_bytes(ring.rgb, "big")):
                    raise RuntimeError(f"LED readback mismatch for {state}: effect={actual} #{rgb:06X}")
        print("All eight LED settings verified")
        return 0
    except KeyboardInterrupt:
        return 130
    except (OSError, RuntimeError, ValueError, yaml.YAMLError) as error:
        parser.error(str(error))


if __name__ == "__main__":
    sys.exit(main())
