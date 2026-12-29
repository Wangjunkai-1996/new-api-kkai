"""Offline replay against the pinned SDK. No signaling, account or window."""
import os
import json
import sys
import asyncio
from pathlib import Path
from types import SimpleNamespace
sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
os.environ.update(KKAI_SKYDIVE_H264_PROBE="1",KKAI_SKYDIVE_RTC_BOUND="1",KKAI_SKYDIVE_INK="1")
import realtime as worker
from skydive import decode_event, ProtocolError
from skydive.command_stream import CommandStream

space = worker.annotation_actions()
session = worker.signaler()._session
assert session["computer"]["drawing"]["supported"] == []
worker.enable_annotations(session)
assert session["computer"]["drawing"]["supported"] == ["ink", "annotations.clear"]
assert worker.VIDEO_PROFILE == "mac-rtc-ink-v1"
assert "read-only chat panel" in session["context"] and "tool text1" in session["context"]

def update(cmd, serial=1):
    return dict(command_id=f"c{serial}",op="ready",command=cmd,input_video_capture_ntp_ms=2300000000001)

def batch(args, n=1):
    return decode_event(json.dumps(dict(type="computer.commands",batch_seq=n,updates=args)))

def project(command):
    return space.project(CommandStream().collect(batch([update(command)]),False).updates[0])

# Public protocol vectors adapted from Magpie's TestInkGestures and
# Freefall docs/protocol.md (coordinates scaled to the selected 960x600 frame).
vectors = [
    dict(tool="bg",gesture="move",points=["30,9"]),
    dict(tool="bg",gesture="down",points=[]),
    dict(tool="bg",gesture="move",points=["50,9"]),
    dict(tool="bg",gesture="hold"),
    dict(tool="bg",gesture="lift"),
    dict(tool="text1",points=["450,190"],text="Saturn"),
    dict(tool="pen",points=["342,237","495,237","495,301","342,301","342,237"]),
]
for v in vectors:
    body=dict(type="computer.ink",**v)
    a=project(body)
    p=worker.annotation_packet(a,body)
    assert p["tool"]==v["tool"] and p["gesture"]==v.get("gesture","stroke")
    assert len(p["points"])==len(v.get("points",[]))
assert project(dict(type="computer.annotations.clear")).kind=="computer.annotations.clear"
assert project(dict(type="computer.text",text="ok")).value=="ok"
reply = dict(type="computer.ink", tool="text1", points=["320,150"], text="Three")
assert worker.annotation_packet(project(reply), reply)["text"] == "Three"
for bad in [dict(text=""), dict(text="x"*501), dict(points=["320,150", "332,167"])]:
    body = {**reply, **bad}
    assert worker.annotation_packet(project(body), body) is None
for kind in ["move","click","press","hotkey","scroll","drag","release","hold","unknown"]:
    assert project(dict(type="computer."+kind)) is None
for points in ([],["-1,1"],["1,600"],["960,0"],["2,3"]*4097,["1.0,2"],[[0,1]],[None]):
    assert project(dict(type="computer.ink",points=points)) is None
b=CommandStream()
begin=dict(command_id="c1",op="begin",command_type="computer.ink",input_video_capture_ntp_ms=2345)
delta=dict(command_id="c1",op="delta",field="points",append=["10,11"])
assert all(space.project(u) is None for u in b.collect(batch([begin,delta]),False).updates)
b.interrupt()
assert space.project(b.collect(batch([update(body)],2),False).updates[0]) is None
try: b.collect(batch([update(body)],3),False)
except ProtocolError: pass
else: raise AssertionError('duplicate')
print("PASS pinned SDK: drawing opt-in, segmented and whole strokes, text, clear, input rejection, dimensions, preview, cancellation, duplicate")

async def relay():
    m=worker.Media()
    commands=[dict(type='computer.ink',**vectors[-1]),dict(type='computer.annotations.clear')]
    commands.append(commands[0])
    received=[]
    m.video=SimpleNamespace(proofs={6:"a"*64},resolve=lambda t,max_age: SimpleNamespace(seq=6) if t==2300000000001 else None)
    class Client:
        _pending_results={"c1","c2","c3"}
        async def events(self):
            for i,cmd in enumerate(commands,1):
                yield SimpleNamespace(action=project(cmd),update=SimpleNamespace(command_id="c"+str(i),command=cmd,capture_ms=2300000000001 if i<3 else 0))
        def send_result(self,key,status,code):
            received.append((key,status))
        async def wait_cancelled(self,key):
            await asyncio.Future()
    def emit(kind,**data):
        if kind=="received":return
        assert data["source_seq"]==6 and data["video_sha256"]=="a"*64
        assert kind==commands[data["id"]-1]["type"]
        m.packet(dict(result=data["id"],ok=True,report=True))
    worker.emit=emit
    await worker.Media.actions(m,Client())
    assert received==[("c1","succeeded"),("c2","succeeded"),("c3","skipped")]
    print("PASS serial ink and clear, proof binding, acknowledgements, stale command skipped")
asyncio.run(relay())
