"""Test entrypoint only. Allow exactly the local mock WebRTC peer."""
import asyncio,ipaddress,runpy,sys
from unittest.mock import patch
from pathlib import Path
sys.path.insert(0,str(Path(__file__).resolve().parent))
if sys.argv[1:] == ["--check"]:
    runpy.run_module("realtime",run_name="__main__")
import realtime
def local_only(sdp):
    addresses=[line.split()[4] for line in sdp.splitlines() if line.startswith('a=candidate:')]
    assert addresses and all(ipaddress.ip_address(a).is_loopback for a in addresses)
for bad in ('127.0.0.1','::1','10.0.0.1','169.254.169.254','224.0.0.1'):
    try:realtime.validate_sdp('a=candidate:0 1 UDP 1 '+bad+' 111 typ host')
    except ValueError:pass
    else:raise AssertionError('non-public ICE candidate')
realtime.validate_sdp=local_only
with patch("aioice.ice.get_host_addresses",return_value=["127.0.0.1"]):
    asyncio.run(realtime.main())
