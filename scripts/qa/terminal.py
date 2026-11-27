import errno, fcntl, os, pty, select, struct, subprocess, sys, tempfile, termios, time
from pathlib import Path
root=Path(__file__).resolve().parents[2]
binary=str(root/'bin/openwe')
output=Path(os.environ.get('OPENWE_QA_OUTPUT',root/'artifacts/qa/terminal'))
output.mkdir(parents=True,exist_ok=True)
demo='--demo' in sys.argv[1:]
core=os.environ.get('OPENWE_XRAY',str(Path.home()/'Library/Application Support/egg/bin/xray'))
with tempfile.TemporaryDirectory() as home:
    pid, fd = pty.fork()
    if pid == 0:
        env=os.environ.copy()
        env.update(HOME=home,TERM='xterm-256color',TERM_PROGRAM='Apple_Terminal',COLORTERM='truecolor')
        env.pop('NO_COLOR',None)
        args=['--demo'] if demo else ['--mode','proxy','--profile','','--core',core]
        os.execve(binary,[binary,*args],env)
    def expect(value):
        target=value.encode()
        result=b''
        limit=time.monotonic()+5
        while time.monotonic()<limit:
            if not select.select([fd],[],[],.15)[0]: continue
            try: data=os.read(fd,65536)
            except OSError as e:
                if e.errno==errno.EIO: break
                raise
            result+=data
            if b'\x1b]11;?' in data: os.write(fd,b'\x1b]11;rgb:1e1e/1e1e/1e1e\x1b\\\x1b[1;1R')
            if target in result: return result
        raise AssertionError((value,result[-2000:]))
    def size(h,w): fcntl.ioctl(fd,termios.TIOCSWINSZ,struct.pack('HHHH',h,w,0,0))
    def send(data): os.write(fd,data);time.sleep(.12)
    try:
        size(20,72)
        first=expect('Введите / для просмотра команд')
        assert 'Openwe'.encode() in first and b'\x1b[48;2;' in first,first
        assert b'Xray' not in first,first
        (output/('demo-initial.ansi' if demo else 'initial.ansi')).write_bytes(first)
        def command(text):
            send(text.encode())
            send(b'\r')
        if demo:
            assert 'Демо'.encode() in first,first
            command('/demo failed')
            expect('другое VPN-подключение')
            command('/demo unknown')
            expect('Пафу нужна помощь.')
            command('/logs')
            expect('Демонстрационный сбой')
            send(b'\x1b');expect('Введите /')
            command('/rules')
            expect('Демонстрационные правила')
            send(b'\x1b');expect('Введите /')
            command('/connect')
            expect('processing')
            expect('connecting')
            expect('connected')
        else:
            send(b'/')
            expect('/connect')
            send(b'\x1b[B');send(b'\t');send(b'\r')
            expect('Журнал')
            send(b'\x1b');expect('Введите /')
        command('/puff')
        xray = 'ядро не запущено в демо' if demo else subprocess.check_output([core,'version'],text=True).split()[1]
        settings = expect(xray)
        for label in ('Настройки', 'Версия Openwe'):
            assert label.encode() in settings
        for removed in ('пакеты гоняю', 'Фоновый запуск без Terminal', 'По правилам» пока недоступен'):
            assert removed.encode() not in settings
        if demo:
            send(b'\x1b[B')  # Skip unavailable macOS autostart in the demo.
            send(b'\r')
            expect('[ Выкл ]')
        send(b'\x1b[F')
        expect('/exit')
        send(b'\x1b');expect('Введите /')
        size(8,24)
        expect('connected' if demo else 'disconnected')
        send(b'\x03')
        _,status=os.waitpid(pid,0)
        assert status==0,status
        print('PTY: ' + ('production demo lifecycle' if demo else 'proxy mode with actual Xray version') + ', /puff, settings, resize 24×8, exit — OK')
    finally:
        os.close(fd)
