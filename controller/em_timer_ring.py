"""
em_timer_ring.py — a running timer's countdown on the Echo's ring
==================================================================
Home Assistant Voice PE shows a running timer on its ring: an arc from 12
o'clock, the fraction of the timer left, shrinking as the time runs out. The
Echo does the same from the `led_timer` message (capability `led_timer`): the
firmware draws it and counts down on its own clock, below every turn animation
and above idle, so a turn, a reply or the ringing alarm takes the ring and the
countdown comes back when they let go (device/internal/server/countdown.go).

This module decides what to send. The timer shown is em_timers.TimerRegistry's
pick (Voice PE's: the running, not paused, timer with the least time left);
the colour is the scene's listening colour (em_scenes.timer_colors), the arc
and its pulse telling it from the listening ring. It is sent on every timer event, again when the Echo
reconnects, and again when the colour changes, since each of those can change
what the ring should show. Firmware without `led_timer` is sent nothing and
shows nothing, as before.

The last countdown sent is kept here per device, as a deadline, so a reconnect
or a colour change can resend it without asking em_esphome. A device this
controller has heard no timer event for (it has just started) is sent nothing:
not knowing is not "no timer", and the Echo's own countdown ends by itself.
"""
from __future__ import annotations

import logging
import time
from typing import Callable, Optional

log = logging.getLogger("echomuse")

# device_id -> (monotonic deadline, total seconds), None for "no timer", or
# absent for "not known".
_shown: dict[str, Optional[tuple[float, float]]] = {}

_clock: Callable[[], float] = time.monotonic


def message(countdown: Optional[tuple[float, float]], colors: list) -> dict:
    """
    The led_timer message for (seconds left, total seconds), or the one that
    clears the countdown when there is nothing to show.
    """
    if not countdown or not colors:
        return {"type": "led_timer", "remainingMs": 0, "totalMs": 0, "colors": []}
    left, total = countdown
    left_ms = int(round(left * 1000))
    total_ms = max(int(round(total * 1000)), left_ms)
    if left_ms <= 0:
        return message(None, colors)
    return {"type": "led_timer", "remainingMs": left_ms, "totalMs": total_ms,
            "colors": [list(c) for c in colors]}


def _current(device_id: str) -> Optional[tuple[float, float]]:
    shown = _shown.get(device_id)
    if shown is None:
        return None
    deadline, total = shown
    left = deadline - _clock()
    if left <= 0:
        _shown[device_id] = None
        return None
    return left, total


async def show(device, countdown: Optional[tuple[float, float]]) -> None:
    """A timer event changed what the ring should show: record it and send it."""
    _shown[device.device_id] = ((_clock() + countdown[0], countdown[1])
                                if countdown else None)
    await refresh(device)


async def refresh(device) -> None:
    """Send the countdown as it stands now: on reconnect, on a colour change."""
    if not getattr(device, "led_timer_capable", False):
        return
    if device.device_id not in _shown:
        return  # no timer event seen since this controller started
    scene = getattr(device, "led_scene", None) or {}
    msg = message(_current(device.device_id), scene.get("timer_colors") or [])
    try:
        await device.send_control(msg)
    except Exception as e:
        # Offline: the next connect resends it.
        log.debug(f"[{device.device_id}] led_timer not sent ({e})")

