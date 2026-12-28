"""Single-order WebRTC ingest. Only bind loopback, even for the sealed tunnel."""
import base64
import asyncio
import re
import time
from unittest.mock import patch

from aiortc import RTCConfiguration, RTCPeerConnection, RTCSessionDescription
from aiortc.sdp import SessionDescription

from encoded import START, Source, check_runtime

PROFILE = 'mac-rtc-local-v2'
HEADER = START + bytes([6, 5, 88]) + b'KKAI-MAC-AVC-001'


def validate_offer(sdp):
    check_runtime()
    if not isinstance(sdp, str) or not 0 < len(sdp) <= 16384:
        raise ValueError('invalid offer')
    session = SessionDescription.parse(sdp)
    if sorted(m.kind for m in session.media) != ['audio', 'video']:
        raise ValueError('unexpected tracks')
    identities = set()
    candidates = []
    for m in session.media:
        codec, = m.rtp.codecs
        fingerprint, = m.dtls.fingerprints
        identities.add((fingerprint.algorithm, fingerprint.value, m.ice.usernameFragment, m.ice.password))
        if (m.direction != 'sendonly' or not m.rtcp_mux or len(m.ssrc) != 1
                or m.profile != 'UDP/TLS/RTP/SAVPF'):
            raise ValueError('unexpected direction or SSRC')
        if m.kind == 'audio':
            if (codec.mimeType.lower(), codec.clockRate, codec.channels) != ('audio/opus', 48000, 2):
                raise ValueError('unexpected audio')
        elif (codec.mimeType.lower(), codec.clockRate, codec.parameters.get('profile-level-id'),
              str(codec.parameters.get('packetization-mode'))) != ('video/h264', 90000, '42e01f', '1'):
            raise ValueError('unexpected video')
        candidates.extend(m.ice_candidates)
    if len(identities) != 1 or fingerprint.algorithm != 'sha-256' or not 1 <= len(candidates) <= 4:
        raise ValueError('invalid bundle')
    if not any(c.component == 1 for c in candidates) or len({c.port for c in candidates}) != 1:
        raise ValueError("unexpected component ports")
    for c in candidates:
        if (c.ip != '127.0.0.1' or c.protocol.lower() != 'udp' or c.type != 'host'
                or c.component not in (1, 2) or not 1024 <= c.port <= 65535):
            raise ValueError('non-local candidate')
    return {m.kind: m.ssrc[0].ssrc for m in session.media}


class Voice:
    """20 ms Opus. Keep a bounded, clocked playout reserve on the ordered tunnel."""
    def __init__(self, decode, notice, *, bound=False):
        # An ordered tunnel can deliver several hundred ms of audio at once.
        # Count source time already buffered, even if the first packet was
        # delayed. Retain the low-delay local UDP path.
        self.bound = bound
        self.fast_start = False
        self.reserve = .600 if bound else 0
        self.capacity = 42 if bound else 10
        self.max_age = self.capacity * .020
        self.decode = decode
        self.notice = notice
        self.turn = self.next = self.gaps = self.received = self.late = 0
        self.active = False
        self.queue = {}
        self.started = False
        self.decoded = self.audible = 0
        self.last_notice = -1
        self.last_audio = None

    def arm(self, turn):
        if type(turn) is not int or turn != self.turn + 1 or turn > 128:
            raise ValueError('invalid voice epoch')
        self.turn = turn
        self.next = 0
        self.queue.clear()
        self.active = True
        # The client waits for voice_ready before opening its input.
        # On the sealed path the ready message and the first captured packet
        # traverse the WAN in opposite directions. Initial setup has its own
        # deadline; once audio arrives the normal starvation check still applies.
        self.armed_at = time.monotonic()
        self.last_audio = self.armed_at + (2.2 if self.bound else .65)
        self.fast_start = self.bound and self.gaps == 0
        self.reserve = .600 if self.bound else 0
        self.started = False

    def mute(self):
        self.active = False
        self.queue.clear()

    def loss(self):
        self.fast_start = False
        if self.bound:
            self.reserve = .600
        self.gaps += 1
        if self.last_notice != self.turn:
            self.last_notice = self.turn
            self.notice('voice_gap', turn=self.turn)

    def add(self, packet, **kwargs):
        index, remainder = divmod(packet.timestamp, 960)
        turn, seq = divmod(index, 4096)
        if remainder or not 2 <= len(packet.payload) <= 1275:
            raise ValueError('bad voice packet')
        if not self.active or turn != self.turn or seq < self.next or seq in self.queue:
            self.late += 1
            return False, []
        if seq >= self.next + self.capacity:
            self.loss()
            self.queue.clear()
            self.next = seq
            self.started = False
        self.last_audio = time.monotonic()
        # A short ready-to-first-packet interval alone is not enough. Require
        # 13 contiguous packets with a stable 20 ms source clock. Delayed
        # batches, reordering or any past loss retain the WAN reserve.
        if self.fast_start:
            if seq == 0:
                self.first_at = self.last_audio
                self.fast_start = self.first_at - self.armed_at <= .180
            elif seq != len(self.queue) or abs(self.last_audio - self.first_at - seq * .020) > .030:
                self.fast_start = False
            elif seq == 12:
                self.reserve = .240
                self.fast_start = False
        self.queue[seq] = (self.last_audio, packet.payload)
        self.received += 1
        return False, []

    def pull(self):
        if not self.active:
            return None
        if not self.queue:
            if self.last_audio is not None and time.monotonic() - self.last_audio > .200:
                self.last_audio = None
                self.started = False
                self.loss()
            return None
        age = time.monotonic() - min(at for at, _ in self.queue.values())
        if not self.started:
            if self.reserve:
                # Project arrivals back to the next 20ms source tick. A burst
                # must not pay a second startup delay on top of network jitter.
                buffered = max(time.monotonic() - at + (seq - self.next) * .020
                               for seq, (at, _) in self.queue.items())
                if buffered < self.reserve:
                    return None
            elif len(self.queue) < 3 and age < .060:
                return None
        self.started = True
        item = self.queue.pop(self.next, None)
        self.next += 1
        if item is None or time.monotonic() - item[0] > self.max_age:
            self.loss()
            return None
        pcm = self.decode(item[1])
        self.decoded += 1
        if len(pcm) == 1920 and max(map(abs, memoryview(pcm).cast('h'))) >= 800:
            self.audible += 1
        return pcm


class Video:
    """Only complete access units can advance the media clock."""
    def __init__(self, media, notify):
        self.media = media
        self.track = media.video
        self.notify = notify
        self.parts = bytearray()
        self.meta = None
        self.last = -1
        self.requested = 0
        self.next_packet = None
        self.window = time.monotonic()
        self.count = self.size = 0

    def recover(self):
        self.meta = None
        self.parts.clear()
        if self.track.sync:
            self.track.reset_stream()
        now = time.monotonic()
        if now - self.requested >= .25:
            self.requested = now
            self.notify('video_keyframe')
            return True, []
        return False, []

    def add(self, packet, **kwargs):
        now = time.monotonic()
        if now - self.window >= 1:
            self.window, self.count, self.size = now, 0, 0
        b = packet._data
        self.size += len(b)
        if self.size > 384 * 1024:
            raise ValueError('video budget')
        if b.startswith(HEADER):
            tail = b[len(HEADER):]
            if not re.fullmatch(b'[0-9a-f]{72}\\x80', tail):
                raise ValueError('invalid frame header')
            seq = int(tail[:8], 16)
            if self.track.last == -1 and seq != 0:
                raise ValueError('missing initial frame')
            if seq <= self.track.last or seq > 1600 or packet.timestamp <= self.last:
                return False, []
            if self.meta or seq != self.track.last + 1 and self.track.sync:
                self.recover()
            self.count += 1
            if self.count > 16:
                raise ValueError('video rate')
            self.meta = Source(seq, self.track.epoch, now, bytes.fromhex(tail[8:-1].decode()),
                               rtp_pts=packet.timestamp)
            self.parts.clear()
        elif self.meta is None or packet.timestamp != self.meta.pts or packet.sequence_number != self.next_packet:
            return self.recover()
        else:
            self.parts.extend(b)
            if len(self.parts) > 128 * 1024:
                raise ValueError('frame budget')
        self.next_packet = (packet.sequence_number + 1) & 65535
        if packet.marker:
            src, self.meta = self.meta, None
            if not self.track.accept(src, bytes(self.parts)):
                return self.recover()
            self.parts.clear()
            self.last = src.pts
            self.media.last = now
            self.media.ready.set()
        return False, []


class ReturnPath(asyncio.DatagramProtocol):
    """Only accept packets from our own ICE socket. Never relay to an SDP-supplied port."""
    def __init__(self, notify):
        self.notify = notify
        self.peer = None

    def datagram_received(self, data, addr):
        if addr == self.peer and 12 <= len(data) <= 2048:
            self.notify('rtc_datagram', data=base64.b64encode(data).decode('ascii'))


class Ingress:
    def __init__(self, media, notify, bound=False):
        self.path = ReturnPath(notify) if bound else None
        self.socket = None
        self.media = media
        self.notify = notify
        self.pc = RTCPeerConnection(RTCConfiguration(iceServers=[]))
        self.voice = Voice(media.decode_voice, notify, bound=bound)
        self.video = Video(media, notify)

    def install(self, receiver, handler, ssrc):
        def ingest(packet, **kwargs):
            try:
                if packet.ssrc != ssrc:
                    raise ValueError('unbound SSRC')
                return handler.add(packet, **kwargs)
            except Exception:
                self.media.finished.set()
                return False, []
        # This aiortc version exposes depayloaded bytes here, before pixel decoding.
        receiver._RTCRtpReceiver__jitter_buffer.add = ingest

    def receive(self, data):
        if self.socket is None or self.path.peer is None or not 12 <= len(data) <= 2048:
            raise ValueError('inactive transport')
        self.socket.sendto(data, self.path.peer)

    async def close(self):
        if self.socket:
            self.path.peer = None
            self.socket.close()
        await self.pc.close()

    async def open(self, offer):
        bindings = validate_offer(offer)
        if self.path:
            self.socket, _ = await asyncio.get_running_loop().create_datagram_endpoint(
                lambda: self.path, local_addr=('127.0.0.1', 0))
            port = self.socket.get_extra_info('sockname')[1]
            # Preserve Pion attributes verbatim. Re-serialising via aiortc omits
            # rtcp-mux for an offer without an explicit a=rtcp port.
            lines = []
            for line in offer.splitlines():
                if line.startswith("a=candidate:"):
                    fields = line.split()
                    fields[5] = str(port)
                    line = ' '.join(fields)
                lines.append(line)
            offer = '\r\n'.join(lines) + '\r\n'
            addresses = {(c.ip, c.port) for m in SessionDescription.parse(offer).media
                         for c in m.ice_candidates}
            if addresses != {('127.0.0.1', port)}:
                raise ValueError('unbound ICE path')
        @self.pc.on('connectionstatechange')
        async def state():
            if self.pc.connectionState in ('failed', 'closed'):
                self.media.finished.set()
        await self.pc.setRemoteDescription(RTCSessionDescription(offer, 'offer'))
        for t in self.pc.getTransceivers():
            self.install(t.receiver, self.voice if t.kind == "audio" else self.video, bindings[t.kind])
        # Each worker owns just one ingress. Never expose host interfaces in its answer.
        with patch('aioice.ice.get_host_addresses', return_value=['127.0.0.1']):
            await self.pc.setLocalDescription(await self.pc.createAnswer())
        answer = self.pc.localDescription.sdp
        if self.path:
            local = SessionDescription.parse(answer)
            peer, = {(c.ip, c.port) for m in local.media for c in m.ice_candidates}
            if peer[0] != '127.0.0.1' or peer[1] < 1024:
                raise ValueError('unexpected local ICE address')
            self.path.peer = peer
        self.notify('rtc_answer', sdp=answer)
