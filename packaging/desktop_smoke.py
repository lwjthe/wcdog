"""Run with python -I packaging/desktop_smoke.py dist/WCDog.exe. Isolated local data only."""
import ctypes as c
from ctypes import wintypes as w
import os, subprocess, sys, tempfile, time, pathlib
u = c.WinDLL('user32')
u.GetDlgItem.restype=w.HWND
u.GetDlgItem.argtypes=[w.HWND,c.c_int]
u.IsWindowEnabled.argtypes=[w.HWND]
u.SendMessageW.argtypes=[w.HWND,w.UINT,w.WPARAM,w.LPARAM]
u.SendMessageW.restype=w.LPARAM
u.SendMessageTimeoutW.argtypes=[w.HWND,w.UINT,w.WPARAM,w.LPARAM,w.UINT,w.UINT,c.c_void_p]
u.RedrawWindow.argtypes=[w.HWND,c.c_void_p,c.c_void_p,w.UINT]

def screenshot(window,dest):
    from PIL import ImageGrab
    assert u.RedrawWindow(window,None,None,0x185)
    c.WinDLL('dwmapi').DwmFlush()
    ImageGrab.grab(window=window).save(dest)
u.GetWindowTextW.argtypes=[w.HWND,w.LPWSTR,c.c_int]
u.SetWindowTextW.argtypes=[w.HWND,w.LPCWSTR]
u.IsWindowVisible.argtypes=[w.HWND]
u.GetWindowThreadProcessId.argtypes=[w.HWND,c.POINTER(w.DWORD)]

def wait(check):
    end=time.monotonic()+6
    while time.monotonic()<end:
        if check(): return
        time.sleep(.05)
    raise AssertionError('timeout '+str(check))

def text(hwnd):
    buf=c.create_unicode_buffer(4096)
    u.SendMessageW(hwnd,13,4096,c.addressof(buf))
    return buf.value

def check_icons(window):
    """Compare each live WM_GETICON bitmap with the matching source ICO size."""
    class IconInfo(c.Structure):
        _fields_=[('icon',w.BOOL),('x',w.DWORD),('y',w.DWORD),
                  ('mask',w.HBITMAP),('color',w.HBITMAP)]
    gdi=c.WinDLL('gdi32')
    u.GetIconInfo.argtypes=[w.HICON,c.POINTER(IconInfo)]
    u.LoadImageW.argtypes=[w.HINSTANCE,w.LPCWSTR,w.UINT,c.c_int,c.c_int,w.UINT]
    u.LoadImageW.restype=w.HICON
    u.DestroyIcon.argtypes=[w.HICON]
    gdi.GetBitmapBits.argtypes=[w.HBITMAP,w.LONG,c.c_void_p]
    gdi.DeleteObject.argtypes=[w.HANDLE]
    def pixels(icon,n):
        info=IconInfo()
        assert icon and u.GetIconInfo(icon,c.byref(info)), 'missing icon'
        try:
            raw=c.create_string_buffer(n*n*4+1)
            assert gdi.GetBitmapBits(info.color,len(raw),raw)==n*n*4, 'unexpected icon dimensions'
            return raw.raw
        finally:
            gdi.DeleteObject(info.color)
            gdi.DeleteObject(info.mask)
    ico=pathlib.Path(__file__).resolve().parents[1]/'internal'/'appicon'/'wcdog.ico'
    u.GetDpiForWindow.argtypes=[w.HWND]
    for kind,metric in [(0,49),(1,11)]:
        n=u.GetSystemMetricsForDpi(metric,u.GetDpiForWindow(window))
        live=u.SendMessageW(window,0x7f,kind,0)
        reference=u.LoadImageW(None,str(ico),1,n,n,0x10)
        try:
            assert pixels(live,n)==pixels(reference,n), 'wrong window icon'
        finally:
            u.DestroyIcon(reference)
    print('PASS small and large window icons match WCDog artwork')

with tempfile.TemporaryDirectory() as data:
    log = tempfile.TemporaryFile()
    p = subprocess.Popen([os.path.abspath(sys.argv[1])],env={**os.environ,'LOCALAPPDATA':data},stderr=log,stdout=log)
    hwnd = None
    @c.WINFUNCTYPE(w.BOOL,w.HWND,w.LPARAM)
    def enum(window,_):
        global hwnd
        pid=w.DWORD()
        u.GetWindowThreadProcessId(window,c.byref(pid))
        if pid.value==p.pid and text(window).startswith('WCDog') and u.IsWindowVisible(window): hwnd=window
        return True
    def ready():
        u.EnumWindows(enum,0)
        return hwnd and u.GetDlgItem(hwnd,101)
    def click(i):
        h=u.GetDlgItem(hwnd,i)
        assert h and u.IsWindowVisible(h),i
        assert u.SendMessageTimeoutW(h,0xf5,0,0,2,2500,None),i
    try:
        wait(ready)
        check_icons(hwnd)
        click(8)
        assert u.IsWindowVisible(u.GetDlgItem(hwnd,601))
        assert not u.IsWindowVisible(u.GetDlgItem(hwnd,101))
        delays=u.GetDlgItem(hwnd,602)
        assert u.SendMessageW(delays,0x146,0,0)==4
        assert not u.IsWindowEnabled(delays)
        for i in (603,605,606):
            assert u.IsWindowVisible(u.GetDlgItem(hwnd,i)) and not u.IsWindowEnabled(u.GetDlgItem(hwnd,i))
        if len(sys.argv)>2:
            screenshot(hwnd,pathlib.Path(sys.argv[2]).with_name('startup-settings.png'))
        click(608)
        assert not u.IsWindowVisible(u.GetDlgItem(hwnd,601))
        print('PASS startup settings, unauthorised session cannot change auto-login or lock tasks')
        click(101)
        path=c.create_unicode_buffer(sys.executable)
        field=u.GetDlgItem(hwnd,201)
        assert u.SendMessageW(field,12,0,c.addressof(path))
        assert text(field)==sys.executable
        u.SendMessageW(u.GetDlgItem(hwnd,204),0x14e,2,0)
        click(205)
        assert '暂停' in text(u.GetDlgItem(hwnd,103))
        click(103)
        assert '恢复' in text(u.GetDlgItem(hwnd,103))
        click(103)
        assert '暂停' in text(u.GetDlgItem(hwnd,103))
        def field_text(i, value):
            buf=c.create_unicode_buffer(value)
            assert u.SendMessageW(u.GetDlgItem(hwnd,i),12,0,c.addressof(buf))
        def pick(query):
            field_text(214,query)
            listing=u.GetDlgItem(hwnd,215)
            wait(lambda: u.SendMessageW(listing,0x18b,0,0)==1)
            assert u.SendMessageW(listing,0x186,0,0)==0
            click(216)
        def monitor():
            assert u.SendMessageW(u.GetDlgItem(hwnd,204),0x14e,2,0)==2
            click(205)
        click(101)
        assert u.IsWindowVisible(u.GetDlgItem(hwnd,8)) and '开机' in text(u.GetDlgItem(hwnd,8))
        assert u.IsWindowVisible(u.GetDlgItem(hwnd,209)), 'missing running process picker'
        script=pathlib.Path(data)/'中文 worker.py'
        script.write_text("open('ran','w').close()",encoding='utf8')
        # Send a Unicode DROPFILES packet to our own client, then check that
        # nothing ran and that a new form contains the dropped source.
        click(207)
        import struct
        k=c.WinDLL('kernel32')
        k.GlobalAlloc.restype=w.HGLOBAL
        k.GlobalLock.argtypes=[w.HGLOBAL]
        k.GlobalLock.restype=c.c_void_p
        k.GlobalUnlock.argtypes=[w.HGLOBAL]
        u.PostMessageW.argtypes=[w.HWND,w.UINT,w.WPARAM,w.LPARAM]
        packet=struct.pack('<5I',20,0,0,0,1)+(str(script)+'\0\0').encode('utf-16le')
        handle=k.GlobalAlloc(0x42,len(packet))
        addr=k.GlobalLock(handle)
        assert addr
        c.memmove(addr,packet,len(packet))
        k.GlobalUnlock(handle)
        assert u.PostMessageW(hwnd,0x233,handle,0)
        wait(lambda: u.IsWindowVisible(field) and text(field)==str(script))
        wait(lambda: 'python.exe' in text(u.GetDlgItem(hwnd,213)).lower())
        assert not (script.parent/'ran').exists()
        if len(sys.argv)>2:
            screenshot(hwnd,pathlib.Path(sys.argv[2]).with_name('add.png'))
        monitor()
        assert u.SendMessageW(u.GetDlgItem(hwnd,110),0x18b,0,0)==2
        assert not (script.parent/'ran').exists()
        click(101)
        click(209)
        child=subprocess.Popen([sys.executable,'-I','-c','import time; time.sleep(45)'])
        try:
            click(217)
            pick('PID '+str(child.pid)+' ')
            assert 'time.sleep' in text(u.GetDlgItem(hwnd,202))
            monitor()
            assert child.poll() is None
            click(101)
            click(210)
            pick('EventLog')
            assert 'EventLog' in text(u.GetDlgItem(hwnd,213))
            monitor()
            assert u.SendMessageW(u.GetDlgItem(hwnd,110),0x18b,0,0)==4
        finally:
            if child.poll() is None: child.terminate()
            child.wait(timeout=5)
        click(2)
        wait(lambda: '已退出' in text(u.GetDlgItem(hwnd,301)))
        click(1)
        # Selecting a filtered row must address the same target after clearing
        # the search, even when there are multiple python.exe instances.
        listing=u.GetDlgItem(hwnd,110)
        field_text(111,'worker.py')
        assert u.SendMessageW(listing,0x18b,0,0)==1
        click(103)
        assert '恢复' in text(u.GetDlgItem(hwnd,103))
        field_text(111,'')
        assert u.SendMessageW(listing,0x188,0,0)==1
        click(103)
        field_text(111,'not-a-target')
        assert u.SendMessageW(listing,0x18b,0,0)==0
        assert not u.IsWindowEnabled(u.GetDlgItem(hwnd,103))
        field_text(111,'')
        u.SendMessageW(listing,0x186,2,0)
        u.SendMessageW(hwnd,0x111,110+(1<<16),listing)
        if len(sys.argv)>2:
            screenshot(hwnd,sys.argv[2])
        click(106)
        if len(sys.argv)>2:
            time.sleep(.2)
            screenshot(hwnd,pathlib.Path(sys.argv[2]).with_name('stability.png'))
        click(404)
        if len(sys.argv)>3:
            # Verify read-only enrollment between the packaged binaries, using
            # an empty center and a private profile on a loopback-only port.
            import http.cookiejar, json, secrets, socket, urllib.request
            with socket.socket() as sock:
                sock.bind(('127.0.0.1',0))
                address='127.0.0.1:'+str(sock.getsockname()[1])
            origin='http://'+address
            server=subprocess.Popen([os.path.abspath(sys.argv[3]),'-listen',address,'-data',str(pathlib.Path(data)/'center')],
                                    stdout=log,stderr=log,creationflags=subprocess.CREATE_NO_WINDOW)
            try:
                http=urllib.request.build_opener(urllib.request.ProxyHandler({}),urllib.request.HTTPCookieProcessor(http.cookiejar.CookieJar()))
                token=''
                def api(op,body=None):
                    req=urllib.request.Request(origin+'/api/'+op,json.dumps(body or {}).encode(),
                        headers={'Content-Type':'application/json','Origin':origin,'X-WCDog':token})
                    with http.open(req,timeout=4) as r:
                        return json.load(r)
                def started():
                    try:
                        return api('session')['Setup']
                    except OSError:
                        return False
                wait(started)
                token=api('setup',{'Password':secrets.token_urlsafe(24)})['Token']
                field_text(111,'worker.py')
                click(9)
                assert u.SendMessageW(u.GetDlgItem(hwnd,504),0x18b,0,0)==4
                field_text(501,origin)
                field_text(502,api('code')['Code'])
                field_text(503,'测试工作站')
                click(508)
                def synced():
                    devices=api('dashboard')['Devices']
                    return devices and devices[0]['Online'] and len(devices[0]['Targets'])==4
                wait(synced)
                assert not any(t['Writable'] for t in api('dashboard')['Devices'][0]['Targets'])
                wait(lambda: text(u.GetDlgItem(hwnd,508))=='保存授权')
                assert text(u.GetDlgItem(hwnd,502))==''
                time.sleep(1.3)  # let the window receive the next agent status
                screenshot(hwnd,pathlib.Path(sys.argv[2]).with_name('binding.png'))
                print('PASS isolated desktop binding, all four targets read-only, search did not change grants')
                click(1)
                field_text(111,'')
            finally:
                if server.poll() is None: server.terminate()
                server.wait(timeout=6)
        click(5)
        assert 'CPU' in text(u.GetDlgItem(hwnd,301))
        if len(sys.argv)>2:
            if len(sys.argv)>3:
                for _ in range(75):
                    if text(u.GetDlgItem(hwnd,301)).count('CPU')>=3: break
                    time.sleep(.2)
                assert text(u.GetDlgItem(hwnd,301)).count('CPU')>=3
            screenshot(hwnd,pathlib.Path(sys.argv[2]).with_name('resources.png'))
        click(6)
        report=text(u.GetDlgItem(hwnd,301))
        assert 'python.exe' in report.lower() and '退出码' in report and 'CPU' in report, report
        click(1)
        click(101)
        trial=pathlib.Path(data)/'trial.cmd'
        trial.write_text('@echo ok>>runs.txt\n',encoding='ascii')
        field_text(201,str(trial))
        assert u.PostMessageW(u.GetDlgItem(hwnd,218),0xf5,0,0)
        dialogs=[]
        @c.WINFUNCTYPE(w.BOOL,w.HWND,w.LPARAM)
        def confirmation(window,_):
            pid=w.DWORD()
            u.GetWindowThreadProcessId(window,c.byref(pid))
            if pid.value==p.pid and u.IsWindowVisible(window) and u.GetDlgItem(window,6):
                body=text(u.GetDlgItem(window,0xffff))
                if 'trial.cmd' in body and '仅监控' in body: dialogs.append(window)
            return True
        def confirmed_trial():
            u.EnumWindows(confirmation,0)
            return dialogs
        wait(confirmed_trial)
        assert u.PostMessageW(u.GetDlgItem(dialogs[0],6),0xf5,0,0)
        runs=trial.parent/'runs.txt'
        wait(lambda: runs.exists() and runs.stat().st_size)
        click(2)
        wait(lambda: any('trial.cmd' in line and '已退出' in line for line in text(u.GetDlgItem(hwnd,301)).splitlines()))
        assert runs.read_text().splitlines()==['ok']
        click(1)
        u.SendMessageW(hwnd,0x10,0,0)
        assert not u.IsWindowVisible(hwnd) and p.poll() is None
        u.SendMessageW(hwnd,0x8001,1,0x203)
        assert u.IsWindowVisible(hwnd)
        print('PASS native window, drag preview, attach process, read service, exit report, trial, pause, resume and tray')
    finally:
        if p.poll() is None: p.terminate()
        p.wait(timeout=5)
        subprocess.run([os.path.abspath(sys.argv[1]),'--stop-agent'],env={**os.environ,'LOCALAPPDATA':data},timeout=15,check=True)
        time.sleep(.25)
        log.seek(0)
        output=log.read(2800)
        if output: print(output.decode('utf8','replace'))
        log.close()
