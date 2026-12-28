"""Targeted local verification for a NewAPI checkout and the Mac fixture bundle."""
import os
from pathlib import Path
import subprocess
import sys
import tempfile

lab = Path(__file__).resolve().parent
app = lab.parents[3]
bundle = Path(sys.argv[1]).resolve()
mac = bundle / 'Mac'
python = sys.executable
env = dict(os.environ, GOPROXY='off', GIT_NO_LAZY_FETCH='1', SKY_TEST_PYTHON=python,
           SKY_FIXTURES=str(bundle / 'fixtures'), PYTHONDONTWRITEBYTECODE='1')
for name in ('SKY_WINDOWS_CLIENT', 'SKY_SUB2_FIXTURE', 'KKAI_SKYDIVE_H264_PROBE', 'SQL_DSN', 'LOG_SQL_DSN'):
    env.pop(name, None)


def run(*args, timeout=30):
    subprocess.run(args, cwd=app, env=env, check=True, timeout=timeout)


with tempfile.TemporaryDirectory() as tmp:
    root = Path(tmp)
    for d in ('Mac', 'Worker', 'raw'):
        (root / d).mkdir()
    for name in ('loop_worker.py', 'realtime.py', 'encoded.py'):
        (root / 'Worker' / name).symlink_to(lab.parent / name)
    (root / 'Worker/peer.py').symlink_to(lab / 'probe_peer.py')
    (root / 'fixtures').symlink_to(bundle / 'fixtures')
    env['SKY_PROBE_ROOT'] = str(root)
    run('swiftc', '-warnings-as-errors', '-parse-as-library', mac/'SessionGate.swift', mac/'GateChecks.swift',
        '-o', root/'gate')
    run(root/'gate')
    run('swiftc', '-warnings-as-errors', '-parse-as-library', mac/'LiveEncoder.swift', mac/'AVCProbe.swift',
        '-o', root/'Mac/loop-check')
    run(python, lab/'audit.py', bundle/'fixtures')
    run(python, lab/'checks.py', '-v')
    run('go', 'test', '-count=1', '-timeout=50s', './controller',
        '-run', '^TestSkydive(VideoProbe|VideoClock|Input|VoiceTransport|WorkerBackpressure)$', timeout=120)
    run('go', 'test', '-v', '-count=1', '-timeout=55s', './router',
        '-run', '^TestSkydive(VideoLoop|KeyToReceipt|LastReceipt)$', timeout=140)
    (root / 'raw').rename(root / 'recorded')
    run(python, lab/'double_hop.py', root)
