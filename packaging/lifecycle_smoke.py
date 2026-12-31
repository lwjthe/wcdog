"""Isolated desktop/agent lifecycle. Only temporary owned commands and data."""
import subprocess, os, pathlib, tempfile, time, sys, sqlite3, json
exe=os.path.abspath(sys.argv[1])
def wait(check,timeout=12):
    start=time.monotonic()
    while time.monotonic()-start<timeout:
        if check():return
        time.sleep(.08)
    raise AssertionError("timeout "+str(check))
with tempfile.TemporaryDirectory() as tmp:
    root=pathlib.Path(tmp)
    env=dict(os.environ,LOCALAPPDATA=tmp)
    work=root/'WCDog'
    work.mkdir()
    db=work/'watch.db'
    tok=root/'stop'
    health='--health' in sys.argv
    heartbeat=root/'heartbeat'
    heartbeat.touch()
    os.utime(heartbeat,(1,1))
    target=root/'sample.py'
    target.write_text("""import time,os,pathlib
p=pathlib.Path(str(os.getpid()))
p.touch()
restart=pathlib.Path("first").exists()
pathlib.Path("first").touch()
for _ in range(1500):
 if restart: pathlib.Path("heartbeat").touch()
 if not p.exists() or pathlib.Path("stop").exists(): break
 time.sleep(.08)
""")
    sql=sqlite3.connect(db)
    sql.execute("create table targets(id text primary key,body text not null)")
    cfg=dict(ID="lifecycle",Path=sys.executable,Source=str(target),Dir=tmp,Args='"'+str(target)+'"',Mode=0,Recovery=dict(Retry=True))
    if health:
        cfg.update(Kind="文件", Endpoint=str(heartbeat), Rule=dict(Action=2))
    sql.execute("insert into targets values(?,?)",('lifecycle',json.dumps(cfg)))
    sql.commit()
    def current():
        return json.loads(sql.execute("select body from targets").fetchone()[0])
    def running():
        v=current()
        return v.get("PID",0)>0 and (root/str(v['PID'])).exists()
    processes=[]
    def launch(*args):
        p=subprocess.Popen([exe,*args],env=env)
        processes.append(p)
        return p
    try:
        if '--login' in sys.argv:
            import psutil
            supervisor=launch('--login')
            owner=psutil.Process(supervisor.pid)
            def helpers():
                return [p for p in owner.children() if os.path.samefile(p.exe(),exe) and '--agent' in p.cmdline()]
            wait(running)
            original=current()['PID']
            wait(lambda:len(helpers())==1)
            first=helpers()[0]
            time.sleep(11)
            first.terminate()
            first.wait(5)
            wait(lambda:len(helpers())==1 and helpers()[0].pid!=first.pid,45)
            second=helpers()[0]
            time.sleep(.7)
            assert current()['PID']==original and current().get('Restarts',0)==0
            (root/str(original)).unlink()
            wait(lambda: running() and current()['PID']!=original)
            assert current()['Restarts']==1
            subprocess.run([exe,'--stop-agent'],env=env,timeout=12,check=True)
            second.wait(5)
            assert supervisor.wait(6)==0
            print('PASS silent login, no manager, recovery after agent crash, original PID retained, exit restart, deliberate stop')
            sys.exit(0)
        agent=launch('--agent')
        wait(running)
        initial=current()['PID']
        if health:
            start=time.monotonic()
            wait(lambda: running() and current()['PID'] != initial,70)
            assert time.monotonic()-start>45
            wait(lambda: sql.execute("select count(*) from events where body like '%首次健康验证通过%'").fetchone()[0]>0,45)
            assert current()['Restarts']==1 and sql.execute("select count(*) from incidents").fetchone()[0]>=2
            print('PASS stale heartbeat, grace, repeated failure, authorized recovery, verified heartbeat')
            sys.exit(0)
        gui=launch()
        time.sleep(1.2)
        assert gui.poll() is None
        if '--revive' in sys.argv:
            import psutil
            def agents():
                return [x for x in psutil.Process(gui.pid).children() if os.path.samefile(x.exe(),exe)]
            agent.terminate()
            agent.wait(5)
            wait(lambda: len(agents())==1)
            revived=agents()[0]
            time.sleep(1)
            assert current()['PID']==initial and revived.is_running()
            (root/str(initial)).unlink()
            wait(lambda: running() and current()['PID']!=initial)
            subprocess.run([exe,'--stop-agent'],env=env,timeout=10,check=True)
            revived.wait(5)
            time.sleep(1.5)
            assert not agents() and current()['Restarts']==1
            print('PASS agent crash, automatic restart, reattach, recovery, intentional stop')
            sys.exit(0)
        gui.terminate()
        gui.wait(5)
        (root/str(initial)).unlink()
        wait(lambda: running() and current()['PID']!=initial)
        second=current()['PID']
        agent.terminate()
        agent.wait(5)
        reopened=launch('--agent')
        time.sleep(1)
        assert reopened.poll() is None and current()['PID']==second
        (root/str(second)).unlink()
        wait(lambda: running() and current()['PID']!=second)
        assert current()['Restarts']==2
        print('PASS desktop exit, restart while detached, agent restart + reattach, second recovery')
    finally:
        subprocess.run([exe,'--stop-agent'],env=env,timeout=15)
        tok.touch()
        for p in processes:
            if p.poll() is None:
                try:p.wait(3)
                except subprocess.TimeoutExpired:p.terminate();p.wait(5)
        sql.close()
        time.sleep(.45)
