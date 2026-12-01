"""
Timers ring on the Echo that set them, and are stopped by voice from anywhere
in earshot.
"""

import asyncio
import contextlib
import shutil

from aioesphomeapi import VoiceAssistantTimerEventType as T

from harness import FakeEcho, FakeHA, wait_for
from test_voice_turn import SPEECH, _connect


@contextlib.asynccontextmanager
async def two_echoes(ctl):
    """Two Echoes in one room, each with HA linked to its satellite."""
    pairs = []
    try:
        for serial in ("G0K0SCEN00A1", "G0K0SCEN00B2"):
            echo = FakeEcho(ctl, device_id=serial)
            await echo.connect()
            port = await wait_for(lambda: ctl.esphome_port(serial), 10,
                                  f"{serial}'s satellite port")
            ha = FakeHA(port)
            await _connect(ha)
            pairs.append((echo, ha))
        yield pairs
    finally:
        for echo, ha in pairs:
            await ha.disconnect()
            await echo.close()


def _won_by(ctl, serial: str) -> list[str]:
    return [line.split("won by ", 1)[1] for line in ctl.log().splitlines()
            if f"[{serial}] arbitration" in line and "won by " in line]


def test_a_wake_word_over_a_ringing_timer_goes_to_the_echo_ringing(scenario):
    """#862: …0C95 was ringing; the wake word went to …15LE, which heard it
    first, and the wrong Echo lit. Here the neighbour hears it first AND
    louder, so neither time nor level would give it to the ringer."""
    assert shutil.which("ffmpeg"), "the alarm sound is decoded with ffmpeg"

    async def body(ctl):
        async with two_echoes(ctl) as [(near, _), (ringer, ringer_ha)]:
            ringer_ha.client.send_voice_assistant_timer_event(
                T.VOICE_ASSISTANT_TIMER_FINISHED, "t1", "pasta", 60, 0, False)
            await wait_for(lambda: ringer.voice, 10, "the alarm to play on the ringing Echo")

            # One utterance, heard by both: the neighbour 60 ms sooner, 20 dB louder.
            near_wake = asyncio.create_task(
                near.wake(SPEECH, level=-40.0, peak=-30.0, barge=False))
            await asyncio.sleep(0.06)
            await ringer.wake(SPEECH, level=-60.0, peak=-50.0, barge=False)
            await near_wake

            await wait_for(lambda: _won_by(ctl, near.device_id) and _won_by(ctl, ringer.device_id),
                           5, "both claims to be decided")
            assert _won_by(ctl, ringer.device_id)[0] == f"{ringer.device_id} (ringing)"
            assert _won_by(ctl, near.device_id)[0].startswith(ringer.device_id)
    scenario(body)


def test_a_running_timer_counts_down_on_the_ring(scenario):
    """HA's timer events become the ring's countdown (led_timer) on an Echo
    that announces it, Voice PE's rule picking the timer: the running, not
    paused, one with the least time left. An Echo without the capability is
    sent nothing."""
    async def body(ctl):
        echo = FakeEcho(ctl, device_id="G0K0SCEN00C3")
        echo.capabilities.append("led_timer")
        await echo.connect()
        port = await wait_for(lambda: ctl.esphome_port(echo.device_id), 10, "the satellite port")
        ha = FakeHA(port)
        await _connect(ha)
        old = FakeEcho(ctl, device_id="G0K0SCEN00D4")
        await old.connect()
        old_port = await wait_for(lambda: ctl.esphome_port(old.device_id), 10, "the old Echo's port")
        old_ha = FakeHA(old_port)
        await _connect(old_ha)
        try:
            def last():
                sent = echo.sent("led_timer")
                return sent[-1] if sent else None

            ha.client.send_voice_assistant_timer_event(
                T.VOICE_ASSISTANT_TIMER_STARTED, "long", "roast", 3600, 3600, True)
            await wait_for(lambda: (last() or {}).get("remainingMs", 0) > 0, 10,
                           "the countdown to reach the Echo")
            m = last()
            assert m["totalMs"] == 3600_000 and 3590_000 < m["remainingMs"] <= 3600_000
            assert m["colors"] == [[0, 180, 0]], "the standard scene's listening colour"

            ha.client.send_voice_assistant_timer_event(
                T.VOICE_ASSISTANT_TIMER_STARTED, "short", "pasta", 600, 540, True)
            await wait_for(lambda: last()["totalMs"] == 600_000, 10, "the shorter timer to be shown")

            ha.client.send_voice_assistant_timer_event(
                T.VOICE_ASSISTANT_TIMER_UPDATED, "short", "pasta", 600, 500, False)
            await wait_for(lambda: last()["totalMs"] == 3600_000, 10,
                           "the paused timer to give way to the running one")

            ha.client.send_voice_assistant_timer_event(
                T.VOICE_ASSISTANT_TIMER_CANCELLED, "long", "roast", 3600, 3000, True)
            await wait_for(lambda: last()["remainingMs"] == 0, 10, "the ring to be cleared")

            old_ha.client.send_voice_assistant_timer_event(
                T.VOICE_ASSISTANT_TIMER_STARTED, "t", "tea", 300, 300, True)
            await asyncio.sleep(1.0)
            assert old.sent("led_timer") == [], "firmware without led_timer is sent nothing"
        finally:
            await ha.disconnect()
            await old_ha.disconnect()
            await echo.close()
            await old.close()
    scenario(body)
