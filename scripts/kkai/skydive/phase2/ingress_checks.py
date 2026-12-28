"""Offline regression tests for the read-only Mac WebRTC transport."""
import asyncio
import os
import sys
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

from skydive.frame_timing import FrameIndex
from probe_peer import reference

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from encoded import EncodedTrack, PacketOnly, fingerprint, payload, split
from ingress import HEADER, Video, Voice


class VoiceTests(unittest.TestCase):
    def setUp(self):
        self.signals = []
        self.voice = Voice(bytes, lambda name, turn: self.signals.append((name, turn)))
        self.voice.arm(1)

    def add(self, seq, turn=1):
        self.voice.add(SimpleNamespace(timestamp=(4096*turn + seq)*960, payload=bytes([8, seq])))

    def test_reorder_duplicate_and_mute(self):
        for i in (0, 2, 2, 1):
            self.add(i)
        self.assertEqual([self.voice.pull()[1] for _ in range(3)], [0, 1, 2])
        self.add(3)
        self.voice.mute()
        self.add(4)
        self.voice.arm(2)
        self.add(5)
        self.assertFalse(self.voice.queue)
        self.assertEqual(self.voice.late, 3)
        self.assertFalse(self.signals)
        with self.assertRaises(ValueError):
            self.voice.arm(2)

    def test_hole_and_bound(self):
        for i in (0, 2, 3):
            self.add(i)
        self.assertEqual(self.voice.pull()[1], 0)
        self.assertIsNone(self.voice.pull())
        self.assertEqual(self.voice.pull()[1], 2)
        self.add(20)
        self.assertEqual(list(self.voice.queue), [20])
        self.assertEqual(self.voice.gaps, 2)
        self.assertEqual(self.signals, [('voice_gap', 1)])

    def test_bound_stable_start_and_network_change(self):
        self.voice = Voice(bytes, lambda k, turn: self.signals.append((k, turn)), bound=True)
        with patch('ingress.time.monotonic') as clock:
            clock.return_value = 10
            self.voice.arm(1)
            for seq in range(13):
                clock.return_value = 10.12 + seq * .020
                self.add(seq)
                if seq < 12:
                    self.assertIsNone(self.voice.pull())
            self.assertEqual(self.voice.pull()[1], 0)
            for seq in range(1, 13):
                clock.return_value = 10.36 + seq * .020
                self.assertEqual(self.voice.pull()[1], seq)
            self.assertFalse(self.signals)
            clock.return_value = 10.7
            self.voice.pull()
            self.assertEqual(self.signals, [('voice_gap', 1)])
            self.voice.mute()
            self.voice.arm(2)
            for seq in range(13):
                clock.return_value = 10.78 + seq * .020
                self.add(seq, 2)
            self.assertIsNone(self.voice.pull())
            self.assertEqual(self.voice.reserve, .600)

    def test_bound_slow_or_batched_start(self):
        for delay, batch in ((.3, False), (.1, True)):
            self.voice = Voice(bytes, lambda *_args, **_kw: None, bound=True)
            with patch('ingress.time.monotonic') as clock:
                clock.return_value = 10
                self.voice.arm(1)
                for seq in range(13):
                    clock.return_value = 10 + delay + (0 if batch else seq * .020)
                    self.add(seq)
                self.assertIsNone(self.voice.pull())
                self.assertEqual(self.voice.reserve, .600)

    def test_tunnel_burst_tail_and_mute(self):
        self.voice = Voice(bytes, lambda k, turn: self.signals.append((k, turn)), bound=True)
        with patch('ingress.time.monotonic') as clock:
            clock.return_value = 10
            self.voice.arm(1)
            self.add(0)
            clock.return_value = 10.392
            for i in range(1, 30):
                self.add(i)
            self.assertIsNone(self.voice.pull())
            self.add(30)
            for i in range(31):
                clock.return_value = 10.392 + i * .020
                self.assertEqual(self.voice.pull()[1], i)
            self.assertFalse(self.signals)
            self.add(31)
            self.voice.mute()
            self.voice.arm(2)
            self.add(32)
            self.assertIsNone(self.voice.pull())
            self.assertFalse(self.voice.queue)

    def test_bound_ready_round_trip_and_starvation(self):
        self.voice = Voice(bytes, lambda k, turn: self.signals.append((k, turn)), bound=True)
        with patch('ingress.time.monotonic') as clock:
            clock.return_value = 10
            self.voice.arm(1)
            clock.return_value = 11.18
            self.assertIsNone(self.voice.pull())
            self.assertFalse(self.signals)
            self.add(0)
            clock.return_value = 11.79
            self.assertEqual(self.voice.pull()[1], 0)
            clock.return_value = 11.81
            self.assertIsNone(self.voice.pull())
            self.assertEqual(self.signals, [('voice_gap', 1)])
            self.voice.arm(2)
            clock.return_value = 14.3
            self.assertIsNone(self.voice.pull())
            self.assertEqual(self.signals[-1], ('voice_gap', 2))

    def test_tunnel_limits_and_loss(self):
        self.voice = Voice(bytes, lambda k, turn: self.signals.append((k, turn)), bound=True)
        with patch('ingress.time.monotonic') as clock:
            clock.return_value = 10
            self.voice.arm(1)
            self.add(0)
            self.add(2)
            clock.return_value = 10.61
            self.assertEqual(self.voice.pull()[1], 0)
            self.assertIsNone(self.voice.pull())
            self.assertEqual(self.voice.gaps, 1)
            self.add(44)
            self.assertEqual(list(self.voice.queue), [44])
            clock.return_value = 11.5
            self.assertIsNone(self.voice.pull())
            self.assertEqual(self.voice.gaps, 3)
            self.assertEqual(self.signals, [('voice_gap', 1)])

    def test_timeout_and_blackout(self):
        with patch('ingress.time.monotonic', return_value=10):
            self.add(0)
            self.assertIsNone(self.voice.pull())
        with patch('ingress.time.monotonic', return_value=11):
            self.assertIsNone(self.voice.pull())
            self.voice.arm(2)
        with patch('ingress.time.monotonic', return_value=12):
            self.assertIsNone(self.voice.pull())
            self.assertIsNone(self.voice.pull())
            self.voice.mute()
            self.assertIsNone(self.voice.pull())
        self.assertEqual(self.signals, [('voice_gap', 1), ('voice_gap', 2)])


class FrameTests(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        self.units = list(reference(Path(os.environ['SKY_FIXTURES'])))
        self.track = EncodedTrack(lambda n: None)
        self.addCleanup(self.track.stop)
        self.track.frames = FrameIndex()
        self.notices = []
        self.video = Video(SimpleNamespace(video=self.track, ready=asyncio.Event()), self.notices.append)

    def submit(self, seq, gap=False, corrupt=False):
        body = self.units[seq]
        digest = bytes(32) if corrupt else fingerprint(payload(split(body)))
        meta = HEADER + f'{seq:08x}{digest.hex()}'.encode() + b'\x80'
        for i, data in enumerate([meta, body]):
            self.video.add(SimpleNamespace(_data=data, timestamp=seq*8311,
                           sequence_number=(65535 + seq*2 + i + int(i and gap)) % 65536, marker=i==1))

    async def test_recovery(self):
        self.submit(0)
        encoder = PacketOnly(self.track.verify_packed)
        encoder.pack(await asyncio.wait_for(self.track.recv(), 1))
        stamp = next(iter(self.track.recent))
        self.assertIsNotNone(self.track.resolve(stamp))
        self.submit(1, gap=True)
        self.assertIsNone(self.track.resolve(stamp))
        self.assertFalse(self.track.proofs)
        self.assertEqual(self.notices, ['video_keyframe'])
        self.submit(2)
        self.assertFalse(self.track.sync)
        self.submit(24)
        p = await asyncio.wait_for(self.track.recv(), 1)
        self.assertEqual(p.pts, 24*8311)
        encoder.pack(p)
        self.assertEqual(list(self.track.proofs), [24])

    async def test_first_and_digest(self):
        with self.assertRaises(ValueError):
            self.submit(24)
        self.submit(0, corrupt=True)
        self.assertFalse(self.video.media.ready.is_set())
        self.assertFalse(self.track.sync)
        self.assertTrue(self.track.queue.empty())


if __name__ == '__main__':
    unittest.main()
