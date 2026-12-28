"""Loopback-only test peer for synthetic audio, video, text and action receipts."""
import asyncio
import json
import os
import struct
import sys
import time
import uuid
from unittest.mock import patch
from aiortc import RTCPeerConnection, RTCConfiguration, RTCSessionDescription

WINDOWS = os.environ.get('SKY_EXPECT_WINDOWS') == '1'
WORKSHOP = os.environ.get('SKY_EXPECT_WORKSHOP') == '1'
APPLIED = os.environ.get('SKY_EXPECT_APPLIED') == '1'
VOICE = os.environ.get('SKY_EXPECT_VOICE') == '1'
FORM = 'KKAI_FORM {"fields":[["姓名","小明"],["想学的内容","摄影"]],"preview":false}'
if WORKSHOP:
    FORM = FORM.replace('"preview":false', '"preview":true')
COMMAND = 'fixture-fill-1'


def capture_time(frame):
    # The SDK labels each encoded H.264 frame with a STIME v3 SEI. Reference
    # an actually decoded frame, never guess a timestamp or skip validation.
    for side in frame.side_data.values():
        payload = bytes(side)
        if payload.startswith(bytes.fromhex('768bb58b6d65473fa68d5354494d4503')) and len(payload) == 40:
            sec, fraction = struct.unpack_from('>II', payload, 16)
            return sec * 1000 + ((fraction * 1000) >> 32)


async def run():
    session_id = 'mock-' + uuid.uuid4().hex
    offer = json.loads(sys.stdin.readline())['offer']
    session = offer['session']
    if WINDOWS:
        assert session['computer']['platform'] == 'windows'
        assert 'Windows window' in session['context']
        assert ('Always use preview false' in session['context']) == (not WORKSHOP)
        assert ('set preview to true' in session['context']) == WORKSHOP
        assert 'macOS' not in session['context']
    else:
        assert session['computer']['platform'] == 'macos'
    pc = RTCPeerConnection(RTCConfiguration(iceServers=[]))
    ch = pc.createDataChannel('', negotiated=True, id=0)
    remote_closed = asyncio.Event()

    @pc.on('connectionstatechange')
    def observe_close():
        if pc.connectionState == 'closed':
            remote_closed.set()

    counts = dict(audio=0, video=0, text=0, audible=0)
    if WINDOWS:
        counts.update(windows=1, stamped=0, proposals=0)
        if APPLIED:
            assert VOICE and WORKSHOP
            counts.update(succeeded=0, changed_frame=0)
        else:
            counts['failed'] = 0
    if VOICE:
        counts['silence'] = 0
    stamp = None
    submitted = None
    tasks = []

    def send(kind, **fields):
        ch.send(json.dumps(dict(type=kind, **fields)))

    def propose():
        # A typed request invalidates the previous SDK frame history.
        if WINDOWS and submitted and stamp and stamp > submitted and not counts['proposals']:
            counts['proposals'] += 1
            send('computer.commands', batch_seq=1, updates=[
                dict(op='ready', command_id=COMMAND, input_video_capture_ntp_ms=stamp,
                     command=dict(type='computer.text', text=FORM))
            ])

    @ch.on('open')
    def opened():
        send('session.created', session=dict(id=session_id))

    @ch.on('message')
    def message(raw):
        nonlocal submitted
        event = json.loads(raw)
        if event['type'] == 'input.text.append' and event['text'] == 'initial SDK check':
            submitted = time.time_ns() // 1_000_000 + 2_208_988_800_000
            counts['text'] += 1
            send('input.accepted', delivery='inference_transport', client_event_id=event['event_id'])
            send('computer.label.updated', label='模拟对端已收到指令')
            propose()
        if WINDOWS and event['type'] == 'computer.command.results':
            for result in event['results']:
                status = (result.get('command_id'), result.get('status'), result.get('code'))
                if APPLIED and status == (COMMAND, 'succeeded', None):
                    counts['succeeded'] += 1
                elif not APPLIED and status == (COMMAND, 'failed', 'invalid_command'):
                    counts['failed'] += 1
                else:
                    counts['unexpected'] = 1
            send('input.accepted', delivery='inference_transport', client_event_id=event['event_id'])

    @pc.on('track')
    def track(t):
        async def drain():
            nonlocal stamp, submitted
            while True:
                frame = await t.recv()
                if t.kind == 'audio':
                    # Use decoded audio activity only. This peer has no speech recognizer.
                    peak = max(abs(x) for x in memoryview(frame.planes[0]).cast('h')[:frame.samples])
                    if peak > 800:
                        counts['audible'] += 1
                        if VOICE and submitted is None:
                            counts['silence'] = 0
                    elif VOICE and submitted is None and counts['audible'] >= 15:
                        counts['silence'] += 1
                        if counts['silence'] >= 30:
                            submitted = time.time_ns() // 1_000_000 + 2_208_988_800_000
                            send('computer.label.updated', label='模拟对端已收到语音')
                if WINDOWS and t.kind == 'video':
                    assert (frame.width, frame.height) == (640, 360)
                    # The updated synthetic card has a dark center. Confirm
                    # both a success result and actual decoded video feedback.
                    if APPLIED and counts['succeeded'] and not counts['changed_frame']:
                        y = frame.planes[0]
                        if memoryview(y)[180 * y.line_size + 320] < 70:
                            counts['changed_frame'] += 1
                            send('computer.label.updated', label='模拟对端已看到预览变化')
                    new_stamp = capture_time(frame)
                    if new_stamp:
                        stamp = new_stamp
                        counts['stamped'] += 1
                        propose()
                counts[t.kind] += 1
        tasks.append(asyncio.create_task(drain()))

    await pc.setRemoteDescription(RTCSessionDescription(offer['transport']['sdp'], 'offer'))
    await pc.setLocalDescription(await pc.createAnswer())
    print(json.dumps({'session': {'id': session_id}, 'transport': {'type': 'webrtc', 'sdp': pc.localDescription.sdp}}), flush=True)
    await asyncio.to_thread(sys.stdin.readline)
    if VOICE:
        # Require a remote WebRTC shutdown before the fixture closes its own peer.
        await asyncio.wait_for(remote_closed.wait(), 1.5)
        counts["remote_closed"] = 1
    for task in tasks:
        task.cancel()
    await asyncio.gather(*tasks, return_exceptions=True)
    await pc.close()
    print(json.dumps(counts), flush=True)
    assert 'unexpected' not in counts and counts['text'] == (0 if VOICE else 1), counts
    assert min(n for k, n in counts.items() if k != 'text') > 0, counts
    if WINDOWS:
        assert counts['proposals'] == counts['succeeded' if APPLIED else 'failed'] == 1


with patch("aioice.ice.get_host_addresses", return_value=["127.0.0.1"]):
    asyncio.run(run())
