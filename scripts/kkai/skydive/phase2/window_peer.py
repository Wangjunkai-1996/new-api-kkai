"""Mock upstream. The reply requires both a real red-to-blue transition and ordered tones."""
import asyncio
import json
from pathlib import Path
import sys
from unittest.mock import patch
import numpy as np
from aiortc import RTCPeerConnection, RTCConfiguration, RTCSessionDescription
from aiortc.mediastreams import MediaStreamError

sys.path.insert(0, str(Path(__file__).resolve().parent))
from probe_peer import capture_time, local


async def main():
    offer = json.loads(sys.stdin.readline())['offer']
    sdp = offer['transport']['sdp']
    local(sdp)
    pc = RTCPeerConnection(RTCConfiguration(iceServers=[]))
    channel = pc.createDataChannel('', negotiated=True, id=0)
    counts = dict(audio=0, audible=0, video=0, text=0, tail=0, mapped=0, red=0, blue=0, closed=0)
    tasks = []
    closed = asyncio.Event()
    tones = [0, 0, 0]
    sent = False

    def send(kind, **kw):
        channel.send(json.dumps(dict(type=kind, **kw)))

    @pc.on('connectionstatechange')
    def observe():
        if pc.connectionState == 'closed':
            closed.set()

    @channel.on('open')
    def opened():
        send('session.created', session=dict(id='loopback-window'))

    @channel.on('message')
    def messages(raw):
        e = json.loads(raw)
        if e['type'] not in ('input.text.append', 'computer.command.results'):
            return
        send('input.accepted', delivery='inference_transport', client_event_id=e['event_id'])
        if e['type'] == 'input.text.append':
            counts['text'] += 1
        else:
            for item in e['results']:
                if item['command_id'] == 'after-gap' and item['status'] == 'succeeded':
                    counts['mapped'] += 1

    def audio(frame):
        counts['audio'] += 1
        pcm = frame.to_ndarray().reshape(-1)[::len(frame.layout.channels)].astype(float)
        if np.max(abs(pcm)) < 900:
            return
        counts['audible'] += 1
        spectrum = abs(np.fft.rfft(pcm * np.hanning(len(pcm))))
        hz = np.argmax(spectrum) * frame.sample_rate / len(pcm)
        for i, expected in enumerate([500, 1100, 1700]):
            if abs(hz - expected) < 70 and (not i or tones[i-1] >= 18):
                tones[i] += 1
        if tones[-1] >= 18:
            counts['tail'] = 1

    @pc.on('track')
    def track_open(track):
        async def drain():
            nonlocal sent
            try:
                while True:
                    frame = await track.recv()
                    if track.kind == 'audio':
                        audio(frame)
                        continue
                    stamp = capture_time(frame)
                    counts['video'] += 1
                    assert (frame.width, frame.height) == (960, 600)
                    rgb = frame.to_ndarray(format='rgb24')[240:350, 350:650].mean(axis=(0, 1))
                    if rgb[0] > 180 and rgb[2] < 70:
                        counts['red'] = 1
                    if counts['red'] and rgb[2] > 180 and rgb[0] < 70:
                        counts['blue'] = 1
                    if not sent and counts['text'] and counts['blue'] and counts['tail']:
                        sent = True
                        send('computer.commands', batch_seq=1, updates=[
                            dict(op='ready', command_id='after-gap', input_video_capture_ntp_ms=stamp,
                                 command=dict(type='computer.text', text='blue-tail'))])
            except MediaStreamError:
                return
        tasks.append(asyncio.create_task(drain()))

    await pc.setRemoteDescription(RTCSessionDescription(sdp, 'offer'))
    await pc.setLocalDescription(await pc.createAnswer())
    local(pc.localDescription.sdp)
    print(json.dumps(dict(session=dict(id='loopback-window'),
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
    counts.update(head_frames=tones[0], middle_frames=tones[1], tail_frames=tones[2])
    print(json.dumps(counts), flush=True)


if __name__ == '__main__':
    with patch('aioice.ice.get_host_addresses', return_value=['127.0.0.1']):
        asyncio.run(main())
