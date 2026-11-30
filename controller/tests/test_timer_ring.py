"""
A running timer's countdown on the ring (em_timer_ring, led_timer).

Home Assistant Voice PE shows a running timer on its ring; the Echo draws the
same from `led_timer` when its firmware announces the capability. The
controller decides which timer (Voice PE's rule: the running, not paused,
timer with the least time left), in which colour (ledTimerColor, else the
scene's), and when to send (every timer event, a reconnect, a colour change).
"""
import asyncio
import os
import re
import sys
from pathlib import Path
from types import SimpleNamespace

sys.path.insert(0, os.path.join(os.path.dirname(__file__), ".."))

import pytest

import _oww_stub
_oww_stub.install()

import _sources  # noqa: E402
import em_controller  # noqa: E402,F401 — must follow the stub
import em_device  # noqa: E402
import em_esphome  # noqa: E402
import em_scenes  # noqa: E402
import em_timer_ring  # noqa: E402
import em_timers as t  # noqa: E402

ROOT = Path(__file__).resolve().parents[2]


@pytest.fixture(autouse=True, scope="module")
def _drop_the_stub():
    yield
    _oww_stub.uninstall()


class Clock:
    def __init__(self, now: float = 1000.0) -> None:
        self.now = now

    def __call__(self) -> float:
        return self.now


@pytest.fixture(autouse=True)
def _ring_clock(monkeypatch):
    clock = Clock()
    monkeypatch.setattr(em_timer_ring, "_clock", clock)
    monkeypatch.setattr(em_timer_ring, "_shown", {})
    return clock


# ── Which timer, from the event stream ──────────────────────────────────────

def _started(reg, tid, left, total=None, active=True, kind=t.TIMER_STARTED):
    return reg.apply(kind, tid, total_seconds=total or left,
                     seconds_left=left, is_active=active)


def test_one_running_timer_is_shown_as_it_counts_down():
    clock = Clock()
    reg = t.TimerRegistry(clock=clock)
    assert reg.countdown() is None
    _started(reg, "a", 300)
    assert reg.countdown() == (300, 300)
    clock.now += 120
    assert reg.countdown() == (180, 300)


def test_the_timer_with_least_time_left_is_shown():
    clock = Clock()
    reg = t.TimerRegistry(clock=clock)
    _started(reg, "long", 600)
    _started(reg, "short", 90, total=120)
    assert reg.countdown() == (90, 120)
    # "long" overtakes once "short" has finished.
    reg.apply(t.TIMER_FINISHED, "short")
    assert reg.countdown() == (600, 600)


def test_a_paused_timer_is_not_shown():
    reg = t.TimerRegistry(clock=Clock())
    _started(reg, "a", 300)
    _started(reg, "a", 250, total=300, active=False, kind=t.TIMER_UPDATED)
    assert reg.countdown() is None
    _started(reg, "a", 250, total=300, active=True, kind=t.TIMER_UPDATED)
    assert reg.countdown() == (250, 300)


def test_an_update_moves_the_countdown():
    clock = Clock()
    reg = t.TimerRegistry(clock=clock)
    _started(reg, "a", 300)
    clock.now += 100
    # "Add five minutes": HA sends UPDATED with the new figures.
    _started(reg, "a", 500, total=600, kind=t.TIMER_UPDATED)
    assert reg.countdown() == (500, 600)


def test_cancelled_and_finished_timers_leave_the_ring():
    reg = t.TimerRegistry(clock=Clock())
    _started(reg, "a", 300)
    reg.apply(t.TIMER_CANCELLED, "a")
    assert reg.countdown() is None
    _started(reg, "b", 300)
    reg.apply(t.TIMER_FINISHED, "b")
    assert reg.countdown() is None


def test_a_timer_past_its_end_is_not_shown():
    # HA cancelled it while it could not reach us: it runs out on its own.
    clock = Clock()
    reg = t.TimerRegistry(clock=clock)
    _started(reg, "a", 60)
    clock.now += 61
    assert reg.countdown() is None


def test_zero_total_is_not_shown():
    reg = t.TimerRegistry(clock=Clock())
    reg.apply(t.TIMER_STARTED, "a")  # no figures: an old caller
    assert reg.countdown() is None


def test_dismissing_an_alarm_keeps_other_timers_counting():
    reg = t.TimerRegistry(clock=Clock())
    _started(reg, "a", 300)
    reg.apply(t.TIMER_FINISHED, "b")
    assert reg.clear() is True
    assert reg.ringing is False
    assert reg.countdown() == (300, 300)
    # ...and that timer still rings when HA says it has finished.
    assert reg.apply(t.TIMER_FINISHED, "a") == t.RING_START


def test_timer_event_from_the_protobuf():
    msg = SimpleNamespace(event_type=1, timer_id="x", name="pasta",
                          total_seconds=600, seconds_left=420, is_active=False)
    ev = t.TimerEvent.from_pb(msg)
    assert ev == t.TimerEvent(t.TIMER_UPDATED, "x", "pasta", 600, 420, False)
    line = ev.describe(t.RING_NONE, 1)
    assert "timer updated paused" in line and "left=420s" in line
    assert "pasta" in line and "ring=none" in line
    assert t.TimerEvent(42).describe(t.RING_NONE, 0).startswith("timer 42 ")


def test_the_protobuf_carries_is_active():
    # The vendored schema is what HA's events are decoded with.
    from esphome.vendor import api_pb2
    fields = {f.name for f in api_pb2.VoiceAssistantTimerEventResponse.DESCRIPTOR.fields}
    assert {"event_type", "timer_id", "name", "total_seconds",
            "seconds_left", "is_active"} <= fields


# ── The ESPHome server hands every event's pick to the ring ────────────────

def _server():
    return em_esphome.DeviceESPhomeServer(
        device_id="TESTDEV00000001", label="Kitchen", mac_address="00:11:22:33:44:55",
        oww_model_id="", port=6053, oww_model_info=None)


def test_every_timer_event_reaches_the_ring():
    server = _server()
    seen, rings = [], []

    async def changed(cd):
        seen.append(cd)

    async def ring():
        rings.append("start")

    server._timer_changed, server._ring_alarm = changed, ring

    async def run():
        await server.on_timer_event(t.TimerEvent(t.TIMER_STARTED, "a", "", 300, 300, True))
        await server.on_timer_event(t.TimerEvent(t.TIMER_FINISHED, "a"))

    asyncio.run(run())
    assert len(seen) == 2
    assert seen[0] is not None and round(seen[0][0]) == 300 and seen[0][1] == 300
    assert seen[1] is None, "a finished timer must leave the ring"
    assert rings == ["start"]


def test_handle_control_wires_the_ring():
    src = _sources.def_source("handle_control")
    assert "timer_changed=functools.partial(em_timer_ring.show, device)" in src
    assert "em_timer_ring.refresh(device)" in src, "a reconnect must resend the countdown"
    assert 'device.led_scene["timer_colors"] = em_scenes.timer_colors(config)' in src
    live = _sources.def_source("apply_live_config")
    assert 'live.led_scene["timer_colors"] = em_scenes.timer_colors(effective)' in live
    assert "em_timer_ring.refresh(live)" in live, "a colour change must resend the countdown"


# ── What is sent ────────────────────────────────────────────────────────────

class FakeDevice:
    def __init__(self, caps=("led_anim", "led_timer"), colors=((200, 170, 120),)):
        self.device_id = "TESTDEV00000001"
        self.capabilities = list(caps)
        self.led_scene = {"timer_colors": [list(c) for c in colors]}
        self.sent = []

    @property
    def led_timer_capable(self):
        return "led_timer" in self.capabilities

    async def send_control(self, msg):
        self.sent.append(msg)


def test_message_shapes():
    m = em_timer_ring.message((90.4, 300), [[1, 2, 3]])
    assert m == {"type": "led_timer", "remainingMs": 90400, "totalMs": 300000,
                 "colors": [[1, 2, 3]]}
    clear = {"type": "led_timer", "remainingMs": 0, "totalMs": 0, "colors": []}
    assert em_timer_ring.message(None, [[1, 2, 3]]) == clear
    assert em_timer_ring.message((0, 300), [[1, 2, 3]]) == clear
    assert em_timer_ring.message((10, 300), []) == clear
    # A total below what is left is raised to it, never sent short.
    assert em_timer_ring.message((10, 5), [[1, 2, 3]])["totalMs"] == 10000


def test_show_sends_the_countdown_in_the_scene_colour(_ring_clock):
    dev = FakeDevice()
    asyncio.run(em_timer_ring.show(dev, (120, 300)))
    assert dev.sent == [{"type": "led_timer", "remainingMs": 120000,
                         "totalMs": 300000, "colors": [[200, 170, 120]]}]


def test_nothing_is_sent_to_firmware_without_the_capability():
    dev = FakeDevice(caps=("led_anim",))
    asyncio.run(em_timer_ring.show(dev, (120, 300)))
    asyncio.run(em_timer_ring.refresh(dev))
    assert dev.sent == []


def test_refresh_resends_what_is_left(_ring_clock):
    dev = FakeDevice()
    asyncio.run(em_timer_ring.show(dev, (120, 300)))
    _ring_clock.now += 30
    dev.led_scene["timer_colors"] = [[0, 0, 200]]
    asyncio.run(em_timer_ring.refresh(dev))
    assert dev.sent[-1] == {"type": "led_timer", "remainingMs": 90000,
                            "totalMs": 300000, "colors": [[0, 0, 200]]}
    # Past its end a refresh clears the ring instead.
    _ring_clock.now += 91
    asyncio.run(em_timer_ring.refresh(dev))
    assert dev.sent[-1]["remainingMs"] == 0


def test_show_none_clears():
    dev = FakeDevice()
    asyncio.run(em_timer_ring.show(dev, (120, 300)))
    asyncio.run(em_timer_ring.show(dev, None))
    assert dev.sent[-1]["remainingMs"] == 0
    asyncio.run(em_timer_ring.refresh(dev))
    assert dev.sent[-1]["remainingMs"] == 0


def test_nothing_is_sent_before_any_timer_event():
    # A controller that has just started does not know whether a timer runs;
    # the Echo's own countdown is left to end by itself.
    dev = FakeDevice()
    asyncio.run(em_timer_ring.refresh(dev))
    assert dev.sent == []


def test_a_send_that_fails_is_not_raised():
    class Offline(FakeDevice):
        async def send_control(self, msg):
            raise ConnectionError("gone")
    asyncio.run(em_timer_ring.show(Offline(), (120, 300)))


def test_device_reports_the_capability():
    d = em_device.Device.__new__(em_device.Device)
    d.capabilities = ["led_timer"]
    assert d.led_timer_capable is True
    d.capabilities = None
    assert d.led_timer_capable is False


# ── The colour ──────────────────────────────────────────────────────────────

@pytest.mark.parametrize("scene,want", [
    ("standard", [[200, 170, 120]]),
    ("airy", [[80, 150, 200]]),
    ("malevolent", [[110, 0, 45]]),
    ("nonsense", [[200, 170, 120]]),
])
def test_scene_defaults(scene, want):
    assert em_scenes.timer_colors({"ledScene": scene}) == want


def test_custom_scene_uses_its_listening_colour():
    cfg = {"ledScene": "custom", "ledListenColor": "#102030"}
    assert em_scenes.timer_colors(cfg) == [[16, 32, 48]]
    assert em_scenes.timer_colors({"ledScene": "custom"}) == [[0, 180, 0]]


def test_pride_shrinks_through_its_rainbow():
    colors = em_scenes.timer_colors({"ledScene": "pride"})
    assert len(colors) == em_scenes.NUM_LEDS
    assert colors == [list(c) for c in em_scenes._RAINBOW]


def test_own_colour_wins_in_every_scene():
    for scene in ("standard", "airy", "malevolent", "pride", "custom"):
        cfg = {"ledScene": scene, "ledTimerColor": "#abcdef"}
        assert em_scenes.timer_colors(cfg) == [[0xab, 0xcd, 0xef]]


@pytest.mark.parametrize("bad", ["", None, "#12345", "red", "#zzzzzz", 7])
def test_unset_or_bad_own_colour_takes_the_scenes(bad):
    assert em_scenes.timer_colors({"ledScene": "airy", "ledTimerColor": bad}) == [[80, 150, 200]]
    assert em_scenes.timer_colors(None) == [[200, 170, 120]]


def test_dashboard_scene_colours_mirror_em_scenes():
    jsx = (ROOT / "controller" / "static" / "dashboard.jsx").read_text()
    block = jsx.split("const TIMER_SCENE_COLORS = {", 1)[1].split("};", 1)[0]
    js = {k: tuple(int(h[i:i + 2], 16) for i in (0, 2, 4))
          for k, h in re.findall(r"(\w+):\s*'#([0-9a-f]{6})'", block)}
    assert js == em_scenes.TIMER_COLORS


def test_the_key_is_a_ring_setting_with_a_scene_default():
    import em_config_sections as cs
    import em_db
    assert "ledTimerColor" in cs.SECTIONS["ring"]["keys"]
    assert em_db.DEFAULT_DEVICE_CONFIG["ledTimerColor"] == ""


# ── Capability, both directions ─────────────────────────────────────────────

def test_led_timer_is_announced_and_gated():
    control_go = (ROOT / "device" / "internal" / "client" / "control.go").read_text()
    caps = re.search(r'func capabilities\(\) \[\]string \{(.*?)\n\}', control_go, re.S).group(1)
    assert '"led_timer"' in caps
    assert '"ledTimerCapable"' in _sources.def_source("merge_device")
    jsx = (ROOT / "controller" / "static" / "dashboard.jsx").read_text()
    assert "!ledTimerCapable" in jsx, "the control must be disabled with the reason on old firmware"
    assert "ledTimerCapable={!device.connected || !!device.ledTimerCapable}" in jsx


# ── Stored only once set ────────────────────────────────────────────────────
# A controller that never had its timer colour set leaves nothing for it in
# the database, so moving back to a release without the setting leaves no
# trace. Reads still see "" through DEFAULT_DEVICE_CONFIG.

def _raw_device(device_id):
    import em_db
    import json
    row = em_db._q1("SELECT config FROM devices WHERE device_id = ?", (device_id,))
    return json.loads(row["config"])


def test_a_fresh_database_and_a_new_echo_store_no_timer_colour(tmp_path):
    import em_db
    em_db.init(str(tmp_path / "t.db"))
    assert "ledTimerColor" not in em_db.get_global_device_config_raw()
    assert em_db.get_global_device_config()["ledTimerColor"] == ""
    em_db.register_new_device("dev1", "10.0.0.9", "vtest")
    assert "ledTimerColor" not in _raw_device("dev1")
    assert em_db.get_effective_device_config("dev1")["ledTimerColor"] == ""


def test_a_fleet_save_stores_the_colour_only_when_set(tmp_path):
    import em_db
    em_db.init(str(tmp_path / "t.db"))
    # The dashboard saves the whole config it read, defaults included.
    em_db.set_global_device_config(em_db.get_global_device_config())
    assert "ledTimerColor" not in em_db.get_global_device_config_raw()
    cfg = em_db.get_global_device_config()
    em_db.set_global_device_config({**cfg, "ledTimerColor": "#abcdef"})
    assert em_db.get_global_device_config_raw()["ledTimerColor"] == "#abcdef"
    # Back to the scene's colour removes it again.
    em_db.set_global_device_config({**cfg, "ledTimerColor": ""})
    assert "ledTimerColor" not in em_db.get_global_device_config_raw()
    assert em_db.get_global_device_config()["ledTimerColor"] == ""


def test_an_echo_overriding_the_ring_keeps_its_scene_colour(tmp_path):
    # A device's own "" is an override of a fleet that picked a colour, so it
    # is kept: dropping it would hand the Echo the fleet's colour.
    import em_db
    em_db.init(str(tmp_path / "t.db"))
    em_db.set_global_device_config({**em_db.get_global_device_config(), "ledTimerColor": "#abcdef"})
    em_db.register_new_device("dev1", "10.0.0.9", "vtest")
    em_db.set_device_config_sections("dev1", ["ring"])
    em_db.set_device_config("dev1", {"ledScene": "airy", "ledTimerColor": ""})
    assert em_db.get_effective_device_config("dev1")["ledTimerColor"] == ""
    assert em_db.get_effective_device_config("dev2-unknown")["ledTimerColor"] == "#abcdef"


def test_stored_form_only_drops_unset_defaults():
    import em_config_sections as cs
    cfg = {"ledTimerColor": "", "ledScene": "", "micGainDb": 0}
    assert cs.stored_form(cfg) == {"ledScene": "", "micGainDb": 0}
    assert cs.stored_form({"ledTimerColor": "#010203"}) == {"ledTimerColor": "#010203"}
    import em_db
    for key, default in cs.UNSET_DEFAULTS.items():
        assert em_db.DEFAULT_DEVICE_CONFIG[key] == default
