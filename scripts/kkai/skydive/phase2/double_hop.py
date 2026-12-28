"""Two independent WebRTC legs on loopback, SDK data channel and packet-only egress."""
import asyncio
import json
import math
import statistics
import sys
import time
from pathlib import Path
from unittest.mock import patch

import av
from aiortc import RTCConfiguration, RTCPeerConnection, VideoStreamTrack
from aiortc.codecs.h264 import H264Encoder
from skydive import AudioInput, SessionSignaler, computer_actions, signaler
from skydive.media import desktop_codecs

from probe_peer import local, reference
sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from encoded import CLOCK, EncodedSession, EncodedTrack, Source, fingerprint, split, payload


class Camera(VideoStreamTrack):
    def __init__(self, units, epoch):
        super().__init__()
        self.units = units
        self.epoch = epoch
        self.emitted = []

    async def recv(self):
        i = len(self.emitted)
        if i == len(self.units):
            await asyncio.Future()
        if not i:
            self.start = time.monotonic()
        await asyncio.sleep(max(0, self.start + i / 12 - time.monotonic()))
        raw = self.units[i]
        # Single-host harness shares source metadata, not compressed payloads.
        src = Source(i, self.epoch, time.monotonic(), fingerprint(payload(split(raw))))
        self.emitted.append(src)
        p = av.Packet(raw)
        p.pts = p.dts = src.pts
        p.time_base = CLOCK
        return p


async def audio():
    while True:
        yield (8500).to_bytes(2, 'little') * 960


async def run(root):
    peer = await asyncio.create_subprocess_exec(
        sys.executable, '-IBu', str(root / 'Worker/peer.py'),
        stdin=asyncio.subprocess.PIPE, stdout=asyncio.subprocess.PIPE)
    start, gateway = (RTCPeerConnection(RTCConfiguration(iceServers=[])) for _ in range(2))

    async def exchange(body):
        local(json.loads(body)['transport']['sdp'])
        peer.stdin.write(b'{"offer":' + body + b'}\n')
        answer = await peer.stdout.readline()
        local(json.loads(answer)['transport']['sdp'])
        return 201, answer

    relay = EncodedTrack(lambda seq: timings.append((seq, time.monotonic())))
    camera = Camera(list(reference(root / 'fixtures')), relay.epoch)
    timings = []
    session = SessionSignaler(exchange, signaler(context="read-only fixture")._session, instant_connect=True)
    sdk = EncodedSession(session, computer_actions(), audio=AudioInput(audio()), video=relay, timeout=6)
    try:
        async with sdk:
            t = start.addTransceiver(camera, direction="sendonly")
            t.setCodecPreferences(desktop_codecs('video'))
            await start.setLocalDescription(await start.createOffer())
            local(start.localDescription.sdp)
            await gateway.setRemoteDescription(start.localDescription)
            vt, = gateway.getTransceivers()
            jitter = vt.receiver._RTCRtpReceiver__jitter_buffer
            add = jitter.add
            origin = None
            errors = []

            def forward(*args, **kwargs):
                nonlocal origin
                pli, frames = add(*args, **kwargs)
                for frame in frames:
                    if origin is None:
                        origin = frame.timestamp
                    seq, remainder = divmod((frame.timestamp - origin) & 0xffffffff, 7500)
                    if remainder or not relay.accept(camera.emitted[seq], frame.data):
                        errors.append(seq)
                return pli, []  # skip stock pixel pipeline at the relay

            jitter.add = forward
            await gateway.setLocalDescription(await gateway.createAnswer())
            local(gateway.localDescription.sdp)
            await start.setRemoteDescription(gateway.localDescription)
            while relay.sent < 4:
                await asyncio.sleep(.01)
            await sdk.send_text_and_wait("initial SDK check")
            received = []
            async for event in sdk.events():
                if event.action is None:
                    continue
                src = relay.resolve(event.update.capture_ms)
                assert src and src is camera.emitted[src.seq]
                received.append((event.action.kind, src.seq))
                key = event.update.command_id
                if key == 'blocked':
                    sdk.send_result(key, 'failed', code='invalid_command')
                else:
                    assert key == 'new' and event.action.value == 'frame-90'
                    sdk.send_result(key, 'succeeded')
                    break
            while sdk.label != 'complete':
                await asyncio.sleep(.01)
            assert received == [('computer.click', 9), ('computer.text', 90)]
            assert not errors and [i for i, _ in timings] == list(range(96))
            assert relay.sent == 96
        assert relay.readyState == 'ended' and not relay.recent
        peer.stdin.close()
        counts = json.loads(await peer.stdout.readline())
        assert await peer.wait() == 0
        assert all(counts[k] == 96 for k in ('slices', 'pixels', 'stamped', 'video'))
        assert all(counts[k] == 1 for k in ('stale', 'mapped', 'closed', 'denied'))
        delays = sorted((at - camera.emitted[i].captured) * 1000 for i, at in timings)
        print(json.dumps(dict(webrtc_hops=2, peer=counts, source_to_repack_median_ms=round(statistics.median(delays), 3),
                              source_to_repack_p95_ms=round(delays[math.ceil(len(delays)*.95)-1], 3))))
    finally:
        await asyncio.gather(start.close(), gateway.close())
        if peer.returncode is None:
            peer.kill()
            await peer.wait()


if __name__ == '__main__':
    with patch('aioice.ice.get_host_addresses', return_value=['127.0.0.1']), \
            patch.object(H264Encoder, 'encode', side_effect=AssertionError('unexpected encoding')) as encoder:
        asyncio.run(asyncio.wait_for(run(Path(sys.argv[1])), 18))
        encoder.assert_not_called()
