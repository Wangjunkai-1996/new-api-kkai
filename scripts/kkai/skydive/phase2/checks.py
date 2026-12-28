"""Targeted offline transport checks. No device input and no outside signaling."""
import asyncio
import hashlib
import os
import random
import sys
import time
import unittest
from dataclasses import replace
from pathlib import Path

import av
import numpy as np
from skydive import ProtocolError, VideoInput
from skydive.frame_timing import FrameIndex, TimedH264Encoder

from probe_peer import capture_time, reference
sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from encoded import PacketOnly, EncodedTrack, Source, fingerprint, payload, split
from realtime import voice_decoder


class Video(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        self.units = list(reference(Path(os.environ['SKY_FIXTURES'])))
        self.track = EncodedTrack(lambda n: None)
        self.track.frames = FrameIndex()
        self.addCleanup(self.track.stop)

    def source(self, i):
        return Source(i, self.track.epoch, time.monotonic(), fingerprint(payload(split(self.units[i]))))

    async def test_unmodified_sdk(self):
        async def packets():
            yield av.Packet(self.units[0])
        with self.assertRaises(ValueError):
            await VideoInput(packets(), fps=12).recv()
        failed = []
        with self.assertRaises(ProtocolError):
            TimedH264Encoder(FrameIndex(), failed.append).pack(av.Packet(self.units[0]))
        self.assertEqual(len(failed), 1)

    async def test_rtp_proof(self):
        t = self.track
        encoder = PacketOnly(t.verify_packed)
        chain = hashlib.sha256()
        for seq in range(3):
            t.submit(seq, self.units[seq])
            pkt = await t.recv()
            with self.assertRaises(ValueError):
                t.verify_packed(seq, bytes(32))
            encoder.pack(pkt)
            chain.update(self.source(seq).digest)
            self.assertEqual(t.proofs[seq], chain.hexdigest())
            with self.assertRaises(ValueError):
                encoder.pack(pkt)

    async def test_bad_input(self):
        for unit in (b'', self.units[1], self.units[0][:12], b'\0\0\0\1\x25foo',
                     self.units[0].replace(b'\x42\xc0\x1f', b'\x64\x00\x1f', 1),
                     self.units[0] * 5, self.units[0] + self.units[1]):
            with self.assertRaises(ValueError):
                self.track.submit(0, unit)
        self.assertEqual(self.track.sent, 0)

    async def test_gap_needs_idr(self):
        t = self.track
        one = self.source(0)
        self.assertTrue(t.accept(one, self.units[0]))
        pkt = await t.recv()
        decoder = av.CodecContext.create('h264','r')
        decoder.thread_count = 1
        f, = decoder.decode(pkt)
        stamp = capture_time(f)
        self.assertEqual(t.resolve(stamp), one)
        self.assertFalse(t.accept(self.source(2), self.units[2]))
        self.assertIsNone(t.resolve(stamp))
        self.assertFalse(t.accept(one, self.units[0]))
        self.assertFalse(t.accept(self.source(3), self.units[3]))
        self.assertTrue(t.accept(self.source(24), self.units[24]))
        self.assertEqual((await t.recv()).pts, 24*7500)

    async def test_source_generation_and_stop(self):
        t = self.track
        self.assertFalse(t.accept(replace(self.source(0), width=1280), self.units[0]))
        self.assertFalse(t.accept(self.source(24), self.units[0]))
        self.assertTrue(t.accept(replace(self.source(0), captured=time.monotonic()-10), self.units[0]))
        await t.recv()
        self.assertIsNone(t.resolve(next(iter(t.recent))))
        t.submit(1, self.units[1])
        t.frames.invalidate()
        await t.recv()
        self.assertIsNone(t.resolve(next(reversed(t.recent))))
        t.submit(2, self.units[2])
        t.stop()
        self.assertFalse(t.accept(self.source(3), self.units[3]))
        self.assertFalse(t.recent)
        self.assertEqual(t.sent, 2)

    async def test_queue_overflow(self):
        for i in range(4):
            self.track.submit(i, self.units[i])
        with self.assertRaises(ValueError):
            self.track.submit(4, self.units[4])
        self.assertFalse(self.track.sync)
        self.assertTrue(self.track.queue.empty())


def accept_tail(packets, turn, expected):
    # Tail tokens are distinct tones in 20 ms Opus frames, not recognized speech.
    # Unknown, reordered, lost or cross-turn audio must not trigger a mock response.
    if [(t, n) for t, n, _ in packets] != [(turn, i) for i in range(len(expected))]:
        return False
    decoder = voice_decoder()
    for (_, _, packet), freq in zip(packets, expected):
        frame, = decoder.decode(av.Packet(packet))
        samples = np.frombuffer(frame.planes[0], dtype='<i2', count=960)[480:].astype(float)
        if np.abs(samples).max() < 800 or np.argmax(abs(np.fft.rfft(samples))) * 100 != freq:
            return False
    return True


class Tail(unittest.TestCase):
    def test_opus_random_end_and_negation(self):
        rng = random.SystemRandom()
        symbols = [600, 1000, 1400, 1800]
        end = rng.sample(symbols, len(symbols))
        # Repeated symbols cover codec start-up and the final cancel/confirm bit.
        for intent in (2200, 2600):
            expected = [f for f in end + [intent] for _ in range(3)]
            enc = av.CodecContext.create("libopus", "w")
            enc.sample_rate, enc.layout, enc.format, enc.bit_rate = 48000, 'mono', 's16', 64000
            enc.open()
            packets = []
            for i, freq in enumerate(expected):
                wave = (13000 * np.sin(2*np.pi*freq*np.arange(960)/48000)).astype('<i2')
                frame = av.AudioFrame.from_ndarray(wave[None,:], format='s16', layout='mono')
                frame.sample_rate = 48000
                packet, = enc.encode(frame)
                packets.append((2, i, bytes(packet)))
            self.assertTrue(accept_tail(packets, 2, expected))
            self.assertFalse(accept_tail(packets[:-1], 2, expected))
            self.assertFalse(accept_tail(packets, 3, expected))
            self.assertFalse(accept_tail(packets[::-1], 2, expected))
            self.assertFalse(accept_tail(packets[:-1]+[(2,14,packets[0][2])], 2, expected))
            self.assertFalse(accept_tail(packets[:-1]+[(2,14,b'\xf8\xff\xfe')], 2, expected))


if __name__ == '__main__':
    unittest.main()
