"""Opt-in read-only Mac probe. Accept only the reviewed 960x600 AVC configuration."""
import asyncio
import hashlib
import time
from collections import OrderedDict
from dataclasses import dataclass
from fractions import Fraction

import aiortc
import av
from aiortc.codecs.h264 import H264Encoder, h264_depayload
from aiortc.mediastreams import MediaStreamError
from skydive import SkydiveSession
from skydive.frame_timing import TimedH264Encoder, timing_nal

CLOCK = Fraction(1, 90000)
START = b'\x00\x00\x00\x01'
# Exact SPS and PPS of the reviewed 960x600 constrained baseline test clip.
PARAMS = (bytes.fromhex('2742c01fab407809bf2a'), bytes.fromhex('28ce3c80'))


def split(data):
    if not 0 < len(data) <= 128 * 1024 or not data.startswith((START, START[1:])):
        raise ValueError("invalid Annex B unit")
    parts = tuple(H264Encoder._split_bitstream(data))
    if not parts or any(not n or n[0] & 128 for n in parts):
        raise ValueError("invalid NAL")
    return parts


def payload(parts):
    # Camera metadata must not supply the outbound STIME. Only the SDK stamps it.
    return tuple(n for n in parts if n[0] & 31 != 6)


def fingerprint(parts):
    return hashlib.sha256(b''.join(START + n for n in parts)).digest()


@dataclass(frozen=True)
class Source:
    seq: int
    epoch: int
    captured: float
    digest: bytes | None = None
    width: int = 960
    height: int = 600
    rtp_pts: int | None = None

    @property
    def pts(self):
        return self.seq * 7500 if self.rtp_pts is None else self.rtp_pts


def check_runtime():
    if (aiortc.__version__, av.__version__) != ('1.17.0', '19.1.0'):
        raise RuntimeError("unreviewed media runtime")


class PacketOnly(H264Encoder):
    """Keep stock RTP packetization, refuse any fallback to the pixel encoder."""
    def __init__(self, packed):
        super().__init__()
        self.packed = packed

    def pack(self, packet):
        pieces, pts = super().pack(packet)
        if not pieces:
            raise ValueError("empty packet")
        # Verify the actual RTP payloads, including fragmented and aggregated NALs.
        restored = b''.join(h264_depayload(piece) for piece in pieces)
        self.packed(pts, fingerprint(payload(split(restored))))
        return pieces, pts

    def encode(self, frame, force_keyframe=False):
        raise RuntimeError("unexpected raw video")


class EncodedSession(SkydiveSession):
    def _add_tracks(self, pc, warmed):
        super()._add_tracks(pc, warmed)
        video, = [t for t in pc.getTransceivers() if t.kind == 'video']
        track, = [t for t in self._tracks if t.kind == 'video']
        slot = '_RTCRtpSender__encoder'
        original = getattr(video.sender, slot, None)
        check_runtime()
        if (not isinstance(track, EncodedTrack) or type(original) is not TimedH264Encoder
                or original.frames is not self.frames):
            raise RuntimeError("unknown sender contract")
        # Per connection only, before negotiation. Keep the SDK's own FrameIndex.
        track.frames = self.frames
        if not hasattr(video.sender, '_RTCRtpSender__force_keyframe'):
            raise RuntimeError("no RTCP keyframe signal")
        track.sender = video.sender
        setattr(video.sender, slot, PacketOnly(track.verify_packed))


class EncodedTrack(aiortc.MediaStreamTrack):
    kind = 'video'

    def __init__(self, packed, refresh=None):
        super().__init__()
        self.packed = packed
        self.refresh = refresh
        self.sender = None
        self.requested_at = None
        self.decoder = av.CodecContext.create("h264", "r")
        self.decoder.thread_count = 1
        self.decoder.options = {"err_detect": "explode"}
        self.frames = None
        self.queue = asyncio.Queue(4)
        self.recent = OrderedDict()
        self.epoch = 0
        self.last = -1
        self.sync = False
        self.sent = 0
        self.proofs = OrderedDict()
        self.chain = hashlib.sha256()
        self.expected = None

    def verify_packed(self, pts, digest):
        if self.expected is None or self.expected[:2] != (pts, digest):
            raise ValueError("RTP video content changed")
        seq = self.expected[2]
        self.expected = None
        self.chain.update(digest)
        self.proofs[seq] = self.chain.hexdigest()
        if len(self.proofs) > 64:
            self.proofs.popitem(last=False)
        self.expected_digest = digest
        self.packed(seq)

    def reset_stream(self):
        self.sync = False
        self.decoder.flush_buffers()
        self.requested_at = None
        self.epoch += 1
        self.recent.clear()
        self.expected = None
        self.proofs.clear()
        self.chain = hashlib.sha256()
        if self.frames is not None:
            self.frames.invalidate()
        while not self.queue.empty():
            self.queue.get_nowait()

    def submit(self, seq, data):
        captured = time.monotonic()
        if type(seq) is not int or seq != self.last + 1 or self.readyState != 'live':
            raise ValueError("unexpected video sequence")
        source = Source(seq, self.epoch, captured)
        if not self.accept(source, data):
            raise ValueError("invalid video")

    def accept(self, source, data):
        if self.readyState != 'live' or source.epoch != self.epoch:
            return False
        try:
            parts = payload(split(data))
            key = parts[:2] == PARAMS and len(parts) == 3 and parts[2][0] & 31 == 5
            if not key and not (len(parts) == 1 and parts[0][0] & 31 == 1):
                raise ValueError("unsupported access unit")
            if ((source.digest is not None and fingerprint(parts) != source.digest)
                    or (source.width, source.height) != (960, 600)
                    or source.seq <= self.last):
                raise ValueError("mismatched source")
            if self.sync and source.seq != self.last + 1:
                raise ValueError("reference gap")
            if not self.sync and not key:
                return False
            # Validate decoding in the isolated worker. Never feed these pixels into an encoder.
            pic, = self.decoder.decode(av.Packet(b''.join(START + part for part in parts)))
            if pic.is_corrupt or (pic.width, pic.height, pic.format.name) != (960, 600, 'yuv420p'):
                raise ValueError("undecodable video")
            generation = self.frames.generation if self.frames is not None else 0
            self.queue.put_nowait((source, parts, generation))
        except (ValueError, av.FFmpegError, asyncio.QueueFull):
            self.reset_stream()
            return False
        self.last, self.sync = source.seq, True
        return True

    async def recv(self):
        while self.readyState == 'live':
            item = await self.queue.get()
            if item is None:
                break
            src, parts, generation = item
            if src.epoch != self.epoch or not self.sync:
                continue
            # aiortc only consumes this RTCP signal for raw-frame encoders.
            # The compressed sender must relay it and coalesce until the next IDR.
            slot = '_RTCRtpSender__force_keyframe'
            if self.sender and self.refresh and getattr(self.sender, slot):
                setattr(self.sender, slot, False)
                if self.requested_at is None:
                    self.requested_at = src.seq
                    self.refresh()
            if parts[-1][0] & 31 == 5:
                self.requested_at = None
            elif self.requested_at is not None and src.seq - self.requested_at >= 24:
                self.stop()
                raise MediaStreamError
            stamp = self.frames.record(src, generation)
            sei = timing_nal(stamp.capture_ms, stamp.elapsed_us)
            packet = av.Packet(b''.join(START + n for n in (*parts[:-1], sei, parts[-1])))
            packet.pts = packet.dts = src.pts
            packet.time_base = CLOCK
            self.recent[stamp.capture_ms] = src
            if len(self.recent) > 64:
                self.recent.popitem(last=False)
            self.expected = (src.pts, fingerprint(parts), src.seq)
            self.sent += 1
            return packet
        raise MediaStreamError

    def resolve(self, capture_ms, max_age=0.7):
        src = self.recent.get(capture_ms)
        if (src is None or self.readyState != 'live' or not self.sync
                or src.epoch != self.epoch or not 0 <= time.monotonic() - src.captured <= max_age):
            return None
        stamp = self.frames.lookup(capture_ms)
        if stamp and (stamp.pts, stamp.width, stamp.height) == (src.pts, src.width, src.height):
            return src
        return None

    def stop(self):
        if self.readyState == 'live':
            super().stop()
            self.reset_stream()
            self.sender = None
            self.queue.put_nowait(None)
