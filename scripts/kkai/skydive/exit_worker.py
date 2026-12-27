"""Test only. Start the isolated loop and exit after acknowledging input."""
import asyncio
import os
from pathlib import Path
import runpy
import sys

root = Path(__file__).resolve().parent
sys.path.insert(0, str(root))
import realtime
original = realtime.emit
def emit(kind, **fields):
    original(kind, **fields)
    if kind == 'received':
        asyncio.get_running_loop().call_later(2, os._exit, 73)
realtime.emit = emit
runpy.run_path(str(root / 'loop_worker.py'), run_name='__main__')
