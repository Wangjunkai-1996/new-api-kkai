"""Local model stand-in. Compare reconstructed NAL units before decoding and pixels after."""
import asyncio
import csv
import ipaddress
import json
import struct
import sys
from pathlib import Path
from unittest.mock import patch

import av
from aiortc import RTCPeerConnection, RTCConfiguration, RTCSessionDescription
from aiortc.codecs.h264 import H264Encoder
from aiortc.mediastreams import MediaStreamError


def reference(root):
    raw = (root / 'hw-12-384-8.h264').read_bytes()
    with (root / 'hw-12-384-8.csv').open() as f:
        for row in csv.DictReader(f):
            n = int(row['h264_bytes'])
            yield raw[:n]
            raw = raw[n:]
    assert not raw


def capture_time(frame):
    times = []
    for side in frame.side_data.values():
        body = bytes(side)
        if len(body) == 40 and body[:16].hex() == '768bb58b6d65473fa68d5354494d4503':
            sec, fraction = struct.unpack_from('>II', body, 16)
            times.append(sec * 1000 + ((fraction * 1000) >> 32))
    stamp, = times
    return stamp


def content(data):
    return [n for n in H264Encoder._split_bitstream(data) if n[0] & 31 in (1, 5, 7, 8)]


def local(sdp):
    ips = [s.split()[4] for s in sdp.splitlines() if s.startswith('a=candidate:')]
    assert ips and all(ipaddress.ip_address(ip).is_loopback for ip in ips)
    assert 'H264/90000' in sdp and 'profile-level-id=42e01f' in sdp and 'VP8/' not in sdp


async def main():
    root = Path(__file__).parent.parent
    live = (root / 'raw').is_dir()
    units = [] if live else list(reference(root / 'fixtures'))
    assert live or len(units) == 96
    offer = json.loads(sys.stdin.readline())['offer']
    assert offer['session']['computer']['platform'] == 'macos'
    local(offer['transport']['sdp'])
    pc = RTCPeerConnection(RTCConfiguration(iceServers=[]))
    ch = pc.createDataChannel('', negotiated=True, id=0)
    counts = dict(audio=0, audible=0, video=0, text=0, slices=0, pixels=0,
                  mapped=0, stale=0, stamped=0, closed=0, denied=0)
    stamps = []
    ssrc = None
    closed = asyncio.Event()
    tasks = []

    def send(kind, **kwargs):
        ch.send(json.dumps(dict(type=kind, **kwargs)))

    @pc.on('connectionstatechange')
    def observe():
        if pc.connectionState == 'closed':
            closed.set()

    @ch.on('open')
    def opened():
        send('session.created', session=dict(id='loopback-avc'))

    @ch.on('message')
    def receive(raw):
        event = json.loads(raw)
        if event['type'] not in ('input.text.append', 'computer.command.results'):
            return
        send('input.accepted', delivery='inference_transport', client_event_id=event['event_id'])
        if event['type'] == 'input.text.append':
            assert event['text'] == 'initial SDK check'
            counts['text'] += 1
            return
        for r in event['results']:
            k = (r['command_id'], r['status'], r.get('code'))
            if k == ('old', 'skipped', 'stale_context'):
                counts['stale'] += 1
            elif k == ('blocked', 'failed', 'invalid_command'):
                counts['denied'] += 1
            elif k == ('new', 'succeeded', None):
                counts['mapped'] += 1
                assert counts['video'] == 96 and counts['denied'] == counts['stale'] == 1
                send('computer.label.updated', label='complete')
            else:
                raise AssertionError(k)

    @pc.on('track')
    def consume(track):
        async def drain():
            decoder = av.CodecContext.create('h264', 'r')
            decoder.thread_count = 1
            try:
                while True:
                    f = await track.recv()
                    if track.kind == 'audio':
                        counts['audio'] += 1
                        if max(abs(x) for x in memoryview(f.planes[0]).cast('h')[:f.samples]) > 800:
                            counts['audible'] += 1
                        continue
                    i = counts['video']
                    ref, = decoder.decode(av.Packet(units[i]))
                    assert f.pts == 7500 * i and (f.width, f.height) == (960, 600)
                    assert f.to_ndarray(format='yuv420p').tobytes() == ref.to_ndarray(format='yuv420p').tobytes()
                    counts['pixels'] += 1
                    stamp = capture_time(f)
                    assert not stamps or stamp > stamps[-1]
                    stamps.append(stamp)
                    counts['stamped'] += 1
                    counts['video'] += 1
                    if live and i == 30:
                        await vt.receiver._send_rtcp_pli(ssrc)
                    if i == 9:
                        send('computer.commands', batch_seq=1, updates=[
                            dict(op='ready', command_id='old', input_video_capture_ntp_ms=stamps[0],
                                 command=dict(type='computer.text', text='obsolete')),
                            dict(op='ready', command_id='blocked', input_video_capture_ntp_ms=stamp,
                                 command=dict(type='computer.click', button='left'))])
                    if i == 95:
                        # Deliberately reference a previous, still valid frame.
                        send('computer.commands', batch_seq=2, updates=[
                            dict(op='ready', command_id='new', input_video_capture_ntp_ms=stamps[90],
                                 command=dict(type='computer.text', text='frame-90'))])
            except MediaStreamError:
                return
        tasks.append(asyncio.create_task(drain()))

    await pc.setRemoteDescription(RTCSessionDescription(offer['transport']['sdp'], 'offer'))
    vt, = [t for t in pc.getTransceivers() if t.kind == 'video']
    jitter = vt.receiver._RTCRtpReceiver__jitter_buffer
    original = jitter.add

    def observe_payload(*args, **kwargs):
        nonlocal ssrc
        ssrc = args[0].ssrc
        pli, frames = original(*args, **kwargs)
        for frame in frames:
            if live:
                units.append((root / 'raw' / f"{len(units)}.avc").read_bytes())
            assert content(frame.data) == content(units[counts['slices']])
            if live and 30 < counts['slices'] < 40 and any(n[0] & 31 == 5 for n in content(frame.data)):
                counts["forced_idr_seq"] = counts['slices']
            counts['slices'] += 1
        return pli, frames

    jitter.add = observe_payload
    await pc.setLocalDescription(await pc.createAnswer())
    local(pc.localDescription.sdp)
    print(json.dumps(dict(session=dict(id='loopback-avc'),
                          transport=dict(type='webrtc', sdp=pc.localDescription.sdp))), flush=True)
    try:
        await asyncio.to_thread(sys.stdin.readline)
        await asyncio.wait_for(closed.wait(), 2)
        counts['closed'] = 1
    finally:
        await pc.close()
        for task in tasks:
            task.cancel()
        for result in await asyncio.gather(*tasks, return_exceptions=True):
            if isinstance(result, Exception):
                raise result
    if live:
        assert 30 < counts["forced_idr_seq"] < 40
    print(json.dumps(counts), flush=True)


if __name__ == '__main__':
    with patch('aioice.ice.get_host_addresses', return_value=['127.0.0.1']):
        asyncio.run(main())
