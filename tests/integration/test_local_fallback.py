"""Offline Linux integration test for the local Xray TCP fallback build."""
import contextlib, json, pathlib, socket, subprocess, sys, tempfile, threading, time

def listen(ip, port=0, backlog=8):
    sock=socket.socket(socket.AF_INET6 if ':' in ip else socket.AF_INET)
    sock.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1)
    sock.bind((ip,port))
    sock.listen(backlog)
    return sock

def serve(sock):
    while True:
        try:
            conn,peer=sock.accept()
        except OSError:
            return
        with conn:
            conn.settimeout(3)
            conn.recv(4096)
            body=peer[0].encode()
            conn.sendall(b'HTTP/1.1 200 OK\r\nConnection: close\r\nContent-Length: '+str(len(body)).encode()+b'\r\n\r\n'+body)

def check(binary,config,original):
    with listen('127.0.0.1') as probe:
        socks=probe.getsockname()[1]
    config['inbounds'][0]['port']=socks
    with tempfile.TemporaryDirectory() as folder, contextlib.ExitStack() as stack:
        path=pathlib.Path(folder)/'test.json'
        path.write_text(json.dumps(config))
        log=stack.enter_context((path.parent/'core.log').open('w+'))
        core=subprocess.Popen([binary,'run','-c',str(path)],stdout=log,stderr=log)
        stack.callback(core.wait)
        stack.callback(core.terminate)
        for _ in range(100):
            try:
                socket.create_connection(('127.0.0.1',socks),.1).close()
                break
            except OSError:
                time.sleep(.03)
        else:
            log.seek(0)
            raise RuntimeError(log.read())
        def hit(host,port,want,user="alice"):
            start=time.monotonic()
            proc=subprocess.run(['curl','--proxy-user',user+':test','--noproxy','','--socks5-hostname',f'127.0.0.1:{socks}','-fsS','--max-time','6',f'http://{host}.test:{port}/'],capture_output=True)
            took=time.monotonic()-start
            got=proc.stdout.decode() or 'failed'
            print(binary,host,got,round(took,3),flush=True)
            if got!=want:
                log.seek(0)
                raise AssertionError(log.read()[-2200:])
            return took
        for mode in ['refused','healthy','timeout','refused-again']:
            with contextlib.ExitStack() as case:
                v4=case.enter_context(listen('127.0.0.1'))
                port=v4.getsockname()[1]
                threading.Thread(target=serve,args=(v4,),daemon=True).start()
                if mode=='healthy':
                    v6=case.enter_context(listen('::1',port))
                    threading.Thread(target=serve,args=(v6,),daemon=True).start()
                if mode=='timeout':
                    # Saturate the IPv6 accept queue. IPv4 stays healthy.
                    case.enter_context(listen('::1',port,0))
                    case.enter_context(socket.create_connection(('::1',port),1))
                print(mode,flush=True)
                if mode=='healthy':
                    hit('dual',port,'::1')
                    hit('only4',port,'127.0.0.2')
                else:
                    delay=hit('dual',port,'failed' if original else '127.0.0.2')
                    if original: return
                    if mode=='timeout': assert 1.8<delay<4
                    else: assert delay<1
                    if mode=='refused':
                        hit('second',port,'127.0.0.3')
                        hit('dual',port,'127.0.0.3',user='bob')
                        hit('strict',port,'failed')
                        hit('noa',port,'failed')
if __name__=='__main__':
    with open(sys.argv[2]) as fh:
        cfg=json.load(fh)
    cfg['inbounds'][0]['settings']={'auth':'password','accounts':[{'user':u,'pass':'test'} for u in ('alice','bob')]}
    rules=cfg['routing']['rules']
    import copy
    personal=copy.deepcopy(rules[2:4])
    for r in personal:
        r['domain']=['full:dual.test']
        r['ruleTag']=r['ruleTag'].replace('xrayctl-domain:2','xrayctl-user-domain:personal')
        r['user']=['bob']
    rules[:0]=personal
    check(sys.argv[1],cfg,len(sys.argv)>3)
