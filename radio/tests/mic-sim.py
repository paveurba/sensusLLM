#!/usr/bin/env -S uv run --script
# /// script
# requires-python = ">=3.10"
# dependencies = ["unicorn>=2.1", "glfw>=2.7"]
# ///
# SPDX-License-Identifier: GPL-3.0-or-later
"""The kit's simulator (kit/sim/ihu-tile-sim.py, unchanged) with a car microphone: coredll's waveIn*, which the kit has no stand-ins for.
What the microphone hears is MIC in the environment:
  speech   quiet, then from 0.6 s 1.6 s of something as loud as a voice in the car's microphone (about 1000 of 32767), then quiet again
  quiet    only the quiet of a car
  dead     nothing at all, as a microphone that gives no sound
It takes the simulator's own arguments, and the same packages (the lines above are the kit's)."""
import importlib.util
import math
import os
import random
import struct
import sys
from pathlib import Path

KIT = Path(os.environ.get('KIT') or Path(__file__).resolve().parents[1] / 'kit')
sys.path.insert(0, str(KIT / 'sim'))
spec = importlib.util.spec_from_file_location('ihu_tile_sim', KIT / 'sim/ihu-tile-sim.py')
sim = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sim)
MIC = os.environ.get('MIC', 'speech')
noise = random.Random(7)


def heard(t):
    """the sample at t seconds"""
    if MIC == 'dead': return 0
    quiet = noise.randint(-40, 40)
    if MIC == 'speech' and 0.6 <= t < 2.2:
        return quiet + int(700 * math.sin(2 * math.pi * 220 * t) + 300 * math.sin(2 * math.pi * 710 * t))
    return quiet


class Mic:
    def waveInOpen(self, handle, device, f, *_):
        form = struct.unpack('<HHIIHHH', self.rd(f, 18))
        if form[:6] != (1, 1, form[2], form[2] * 2, 2, 16): self.problem(f'waveInOpen with {form}')
        print(f'sim: the microphone opens on device {device if device != 0xFFFFFFFF else "any"} at {form[2]} a second')
        self.mic_rate, self.mic_queue, self.mic_started, self.mic_done = form[2], [], None, 0
        self.w32(handle, 0x7200); return 0
    def waveInPrepareHeader(self, h, p, n, *_):
        if n != 32: self.problem(f'a wave header of {n} bytes')
        return 0
    def waveInUnprepareHeader(self, *_): return 0
    def waveInAddBuffer(self, h, p, n, *_):
        if self.r32(p + 16) & 1: self.problem('a microphone buffer given back while it is marked done')
        self.mic_queue.append(p); return 0
    def waveInStart(self, *_): self.mic_started = self.now(); return 0
    def waveInReset(self, *_):
        for p in self.mic_queue: self.w32(p + 16, self.r32(p + 16) | 1)
        self.mic_queue = []; return 0
    def waveInClose(self, *_): print(f'sim: the microphone closes after {self.mic_done / self.mic_rate:.2f} s'); self.mic_started = None; return 0

    def pump(self, wait=0):
        start = getattr(self, 'mic_started', None)
        while start is not None and self.mic_queue:
            p = self.mic_queue[0]
            n = self.r32(p + 4) // 2
            if start + (self.mic_done + n) / self.mic_rate > self.now(): break
            self.mic_queue.pop(0)
            s = [max(-32768, min(32767, heard((self.mic_done + i) / self.mic_rate))) for i in range(n)]
            self.wr(self.r32(p), struct.pack(f'<{n}h', *s))
            self.w32(p + 8, n * 2); self.w32(p + 16, self.r32(p + 16) | 1)
            self.mic_done += n
        return super().pump(wait)


sim.TileSim = type('TileSim', (Mic, sim.TileSim), {})
sim.main()
