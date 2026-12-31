"""Short idle working-set sample. Windows Python with psutil, use an isolated temporary data folder."""
import ctypes as c
from ctypes import wintypes as w
import os
import statistics
import subprocess
import sys
import tempfile
import time
import psutil

u=c.WinDLL('user32')
u.GetWindowThreadProcessId.argtypes=[w.HWND,c.POINTER(w.DWORD)]
u.PostMessageW.argtypes=[w.HWND,w.UINT,w.WPARAM,w.LPARAM]
u.IsWindowVisible.argtypes=[w.HWND]
u.GetClassNameW.argtypes=[w.HWND,w.LPWSTR,c.c_int]
exe=os.path.abspath(sys.argv[1])
with tempfile.TemporaryDirectory() as data:
    p=subprocess.Popen([exe],env={**os.environ,'LOCALAPPDATA':data})
    hwnd=None
    @c.WINFUNCTYPE(w.BOOL,w.HWND,w.LPARAM)
    def match(h,_):
        global hwnd
        pid=w.DWORD()
        u.GetWindowThreadProcessId(h,c.byref(pid))
        if pid.value==p.pid and u.IsWindowVisible(h):
            buf=c.create_unicode_buffer(64)
            u.GetClassNameW(h,buf,64)
            if buf.value=='WCDog.Native': hwnd=h
        return True
    try:
        start=time.monotonic()
        while not hwnd and time.monotonic()-start<6:
            u.EnumWindows(match,0)
            time.sleep(.05)
        assert hwnd and u.PostMessageW(hwnd,16,0,0)
        time.sleep(.5)
        assert not u.IsWindowVisible(hwnd)
        process=psutil.Process(p.pid)
        agents=[x for x in process.children() if os.path.samefile(x.exe(),exe)]
        assert len(agents)==1
        processes=[process,*agents]
        samples=[]
        for item in processes:item.cpu_percent()
        for _ in range(12):
            time.sleep(1)
            samples.append(sum(item.memory_info().rss for item in processes) / 2**20)
        print('Windows x64, 12s, empty list in tray, UI + agent')
        print(f'file {os.path.getsize(exe)/2**20:.2f} MiB, working set mean {statistics.mean(samples):.2f} MiB, max {max(samples):.2f} MiB, total CPU {sum(item.cpu_percent() for item in processes)/psutil.cpu_count():.3f}%')
    finally:
        if p.poll() is None: p.terminate()
        p.wait(timeout=5)
        subprocess.run([exe,'--stop-agent'],env={**os.environ,'LOCALAPPDATA':data},timeout=15,check=True)
        time.sleep(.25)
