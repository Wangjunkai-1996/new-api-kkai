"""Compare old same-host fixture clocks. A pass here never claims ASR accuracy."""
import csv
import json
import sys
from collections import defaultdict
from decimal import Decimal
from pathlib import Path


def load(path):
    events = defaultdict(list)
    with path.open() as f:
        for at, key, n in csv.reader(f):
            events[key].append(Decimal(at))
    return events


def elapsed(begin, end):
    return round(float((end - begin) * 1000), 2)


def audit(path):
    c = load(path / 'events.csv')
    peer = load(path / 'peer.csv')
    report = {'case': path.name, 'ready_ms': elapsed(*c['start'], *c['ready']),
              'changes_ms': elapsed(*c['press'], *peer['seen']),
              'stop_ms': elapsed(*c['stop'], *c['stopped']),
              'settle_ms': elapsed(*c['stop'], *c['billed']),
              'acks': len(c['ack']), 'overwritten': None, 'turns': []}
    errors = []
    if report['acks'] != 3:
        errors.append('missing-ack')
    for i, name in enumerate(('form', 'follow', 'translate'), 1):
        begin, = c[name + '_begin']
        eos, = c[name + '_eos']
        at, = peer['mock' + str(i)]
        loud = peer['loud' + str(i)]
        if not loud or not begin < eos or max(loud) > at:
            raise ValueError('incomplete fixture')
        prior = sum(t < begin for t in loud)
        if prior:
            errors.append('foreign-' + name)
        if at < eos:
            errors.append('early-' + name)
        report['turns'].append(dict(turn=i, prior=prior, end_to_peer_ms=elapsed(eos, at)))
    transport = path / 'transport.csv'
    if transport.exists():
        depth = dropped = popped = 0
        with transport.open() as f:
            for _, tag, n in csv.reader(f):
                if tag == 'image':
                    continue
                if int(n) != depth or tag not in ('audio', 'render'):
                    raise ValueError('unexplained queue state')
                if tag == 'audio':
                    dropped += int(depth == 12)
                    depth = min(depth + 1, 12)
                elif depth:
                    depth -= 1
                    popped += 1
        if dropped + popped + depth != len(c['opus']):
            raise ValueError('unmatched audio')
        report.update(overwritten=dropped, consumed=popped, outstanding=depth)
        if dropped or depth:
            errors.append('audio-incomplete')
    report['errors'] = errors
    return report


if __name__ == '__main__':
    for name in ('regular1', 'regular2', 'regular3', 'traced', 'slowB', 'slowC', 'slowTrace'):
        result = audit(Path(sys.argv[1]) / name)
        print(json.dumps(result))
        if bool(result['errors']) != name.startswith('slow'):
            raise SystemExit('unexpected classification: ' + name)
        if name == 'slowTrace' and result['overwritten'] != 366:
            raise SystemExit('trace no longer reproduces overwrite')
