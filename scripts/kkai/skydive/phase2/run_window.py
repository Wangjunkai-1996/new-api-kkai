"""Build & run the Mac single-window loop on the local desktop with a fake account."""
import argparse
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('mac', type=Path, help='directory with build.sh and RTC/')
    parser.add_argument('--mode', choices=('clean', 'impaired', 'blackout', 'all'), default='all')
    parser.add_argument('--bound', action='store_true', help='exercise the sealed order transport')
    args = parser.parse_args()
    mac = args.mac.resolve(strict=True)
    lab = Path(__file__).resolve().parent
    app = lab.parents[3]
    env = {k: v for k, v in os.environ.items() if not k.startswith(
        ('SKY_', 'KKAI_', 'NEWAPI_', 'SQL_', 'LOG_SQL_', 'REDIS_', 'NODE_', 'GOFLAGS'))}
    env.update(GOPROXY='off', GIT_NO_LAZY_FETCH='1', SKY_TEST_PYTHON=sys.executable,
               PYTHONDONTWRITEBYTECODE='1', NO_PROXY='127.0.0.1,localhost')
    deadline = time.monotonic() + 220

    def run(command, cwd, **extra):
        subprocess.run(command, cwd=cwd, check=True, env={**env, **extra},
                       timeout=min(110, deadline - time.monotonic()))

    with tempfile.TemporaryDirectory(prefix='sky-window-') as tmp:
        root = Path(tmp).absolute()
        env['SKY_RTC_ROOT'] = str(root)
        worker = root / 'Worker'
        worker.mkdir()
        (root / 'Mac').mkdir()
        for f in ('loop_worker.py', 'realtime.py', 'encoded.py', 'ingress.py'):
            (worker / f).symlink_to(lab.parent / f)
        (worker / 'peer.py').symlink_to(lab / 'window_peer.py')
        run(['go', 'test', '-mod=readonly', '-c', '-o', root / 'router.test', './router'], app)
        for mode in ('clean', 'impaired', 'blackout'):
            if args.mode not in ('all', mode):
                continue
            print('Window test', mode, flush=True)
            tag = {'impaired': 'impair', 'blackout': 'blackout'}.get(mode)
            tags = ['-tags', tag] if tag else []
            flags = ['-D', tag.upper()] if tag else []
            if args.bound:
                env['SKY_TEST_BOUND'] = '1'
                tags = ['-tags', 'bound ' + (tag or '')]
                flags.extend(['-D', 'BOUND'])
            run(['go', 'build', '-mod=readonly', *tags, '-buildmode=c-archive', '-o',
                 root / 'rtc.a', '.'], mac / 'RTC', CGO_CFLAGS='-O2 -mmacosx-version-min=26.0',
                CGO_LDFLAGS='-mmacosx-version-min=26.0')
            sources = sorted(p for p in mac.glob('*.swift') if p.name != 'Icon.swift')
            run(['swiftc', '-swift-version', '5', '-parse-as-library', '-target', 'arm64-apple-macos26.0',
                 '-import-objc-header', root / 'rtc.h', root / 'rtc.a', '-lresolv', '-framework',
                 'SystemConfiguration', '-framework', 'Security', '-D', 'UI_CHECK', '-D', 'RTC_CHECK',
                 *flags, *sources, mac / 'Tests/WindowCheck.swift', '-o', root / 'Mac/loop-check'], mac)
            run([root / 'router.test', '-test.timeout=48s', '-test.v', '-test.run',
                 '^TestSkydiveWindowRTC$'], app / 'router')


if __name__ == '__main__':
    main()
