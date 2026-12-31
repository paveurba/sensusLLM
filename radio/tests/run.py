#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Runs the built program in the kit's simulator, and qml/ in the PC's Qt 6 with a stand-in for the program.

  run.py package-folder/ output-folder/ [part...]
  NET=1 make test       also asks a real server through the PC's internet (NET_SERVER, default llm.upanet.org) with a token that is not real:
                        it shows DNS, TCP, TLS and HTTP end to end, and that the server refuses the token

kit/sim/ihu_app.py has the helpers and says what this cannot show."""
import os
import sys
from pathlib import Path

KIT = Path(os.environ.get('KIT') or Path(__file__).resolve().parents[1] / 'kit')
sys.path.insert(0, str(KIT / 'sim'))
from ihu_app import App  # noqa: E402

app = App(sys.argv[1], sys.argv[2], sys.argv[3:])
TOKEN = 'sim-test-token-not-a-real-one-0001'
SERVER = os.environ.get('NET_SERVER', 'llm.upanet.org')
CONF = f'# a test\nserver=https://{SERVER.upper()}/\ntoken={TOKEN}\nagent=claude\nquestion=Say "hi"\\.\n'


def secret(log, *files):
    """the token must be in no log and no report"""
    return [f'the token is in {name}' for name, text in (('the log', log), *files) if TOKEN in text]


def stick(text):
    def put(root): (root / 'UH1/sensusllm.conf').write_text(text, encoding='utf-8')
    return put


def saved(name, text=CONF):
    def put(root):
        d = app.data(name)
        d.mkdir(parents=True, exist_ok=True)
        (d / 'sensusllm.conf').write_text(text, encoding='utf-8')
    return put


def nothing():
    """without settings it says so and asks for nothing"""
    log, bad, _ = app.unit('nothing', '--state 0.3,3 --signal 1,tested --signal 1.5,asked,0 --exit-after 3')
    return bad + ['no "no server set"'] * ('[llm] no server set' not in log) + ['it went on the network'] * ('the way to' in log)


def usb():
    """the settings come from the stick, only after the yes, and are kept on the unit's disk"""
    log, bad, root = app.unit('usb', '--state 0.3,3 --signal 1,loaded --signal 3,chosen,1 --exit-after 5', before=stick(CONF))
    f = app.data('usb') / 'sensusllm.conf'
    kept = f.read_text(encoding='utf-8') if f.exists() else ''
    bad += ['not found on the stick'] * ('Found \\UH1\\sensusllm.conf: server ' + SERVER not in log)
    bad += ['not saved'] * (f'server={SERVER}\n' not in kept or f'token={TOKEN}\n' not in kept)
    log2, bad2, _ = app.unit('usb', '--state 0.3,3 --exit-after 2')
    return bad + bad2 + ['not given back at the next start'] * ('[llm] server set, 1 questions' not in log2) + secret(log + log2)


def refused():
    """a server from the stick is not taken without the yes, and a broken file is not offered at all"""
    log, bad, _ = app.unit('refused', '--state 0.3,3 --signal 1,loaded --signal 3,chosen,0 --exit-after 5', before=stick(CONF))
    bad += ['taken without a yes'] * (app.data('refused') / 'sensusllm.conf').exists()
    log2, bad2, _ = app.unit('broken', '--state 0.3,3 --signal 1,loaded --signal 3,chosen,1 --exit-after 5', before=stick('server=llm.example.com\ntoken=short\n'))
    bad2 += ['no word on the mistake'] * ('shorter than 24' not in log2) + ['a broken file was taken'] * (app.data('broken') / 'sensusllm.conf').exists()
    return bad + bad2 + secret(log + log2)


def net():
    """the test against a real server: the way works, the token that is not real is refused, and the report is written"""
    log, bad, root = app.unit('net', '--state 0.3,3 --signal 1,tested --exit-after 90', before=saved('net'))
    rep = app.data('net') / 'report.txt'
    on_stick = root / 'UH1/sensusllm-report.txt'
    report = rep.read_text(encoding='utf-8') if rep.exists() else ''
    for want in ('HTTPS /health: 200 ok', 'does not accept the token', 'DNS '):
        if want not in log: bad.append(f'no {want!r} in the log')
    bad += ['no report'] * ('HTTPS /health: 200' not in report) + ['no report on the stick'] * (not on_stick.exists())
    return bad + secret(log, ('the report', report))


def blocked():
    """the unit blocks the way: it says so"""
    log, bad, _ = app.unit('blocked', '--state 0.3,3 --signal 1,tested --net blocked --exit-after 30', before=saved('blocked'))
    return bad + ['no word on the block'] * ('blocked by the unit' not in log)


def question():
    """a question with the token that is not real: the server's 401 is told"""
    log, bad, _ = app.unit('question', '--state 0.3,3 --signal 1,asked,0 --exit-after 90', before=saved('question'))
    return bad + ['no 401'] * ('does not accept the token' not in log) + secret(log)


def tap_question(p, i):
    """the question buttons come from a Repeater: Qt 6 gives them a place among the column's items, but no QObject parent for findChild"""
    from PySide6.QtCore import QPoint, Qt
    from PySide6.QtTest import QTest
    p.wait(300)                                           # a Column places new items at the next frame
    items = [c for c in p.find('asks').childItems() if c.objectName().startswith('ask')]
    if i >= len(items): p.bad.append(f'no question button {i}: {len(items)} of them'); return
    c = items[i].mapToScene(items[i].boundingRect().center())
    QTest.mouseClick(p.view, Qt.LeftButton, Qt.NoModifier, QPoint(int(c.x()), int(c.y())))
    p.app.processEvents()


def page():
    p = app.page()
    if p.bad: return p.result()
    for s in ('tested', 'asked', 'loaded', 'chosen'): p.hear(s)
    p.expect('at first', p.find('where').property('text').startswith('Needs your own sensusLLM server'), True)
    im = p.shot('tile')
    p.outside(im, (4, 600), (300, 315), (300, 900))
    p.tap('load')
    p.set('pendingServer', SERVER); p.set('pending', 1)
    p.shot('ask-server')
    p.tap('use')
    p.set('pending', 0)
    p.set('server', SERVER); p.set('questions', 'Say hello to the driver in one short sentence.\nСколько километров от Риги до Вильнюса?'); p.set('configured', 1)
    p.tap('test')
    tap_question(p, 0)
    p.expect('told to the program', p.told, [('loaded',), ('chosen', 1), ('tested',), ('asked', 0)])
    p.tap('fullScreen')
    p.place(10, 56, 748, 856, 1)
    p.set('answer', 'Рига — Вильнюс: около 300 километров по дороге.')
    p.set('progress', 'Question 2 to claude, 70 bytes.\nDNS 40 ms, TCP 60 ms to 188.166.16.157 (address 1 of 1).\nAnswer: 47 letters in 3100 ms.')
    tap_question(p, 1)
    p.expect('the second question', p.told[-1], ('asked', 1))
    p.shot('full')
    return p.result()


jobs = {'nothing': nothing, 'usb': usb, 'refused': refused, 'words': app.words}
if os.environ.get('NET'): jobs.update({'net': net, 'blocked': blocked, 'question': question})
results = app.together(jobs)
results.update(app.usual())
if not app.only or 'page' in app.only: results['page'] = page()     # last and here: Qt wants the first thread
app.report(results)
