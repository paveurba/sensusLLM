#!/usr/bin/env python3
"""Puts the radio app's package into this repository's Homebrew store: packages/<id>-<version>.zip and spappstore.json.

  python3 tools/store.py                  after `make dist` in radio/ (see radio/README.md)

The newest version is the app's entry; older ones stay under "versions", so Homebrew can go back. Run it once per release, then commit."""
import hashlib
import json
import re
import shutil
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
conf = dict(re.findall(r'^(\w+)\s*=\s*([^;\n]*[^;\s])', (ROOT / 'radio/app.conf').read_text(), re.M))
pid, version, code = f'0x{int(conf["PackageID"], 0):08X}', conf['VersionName'], int(conf['Version'])
built = ROOT / 'radio/dist' / f'{Path(conf["ViewProcess"]).stem}-{version}.zip'
if not built.exists(): sys.exit(f'{built.relative_to(ROOT)} is missing: make dist in radio/ first')
name = f'{pid}-{version}.zip'
(ROOT / 'packages').mkdir(exist_ok=True)
shutil.copyfile(built, ROOT / 'packages' / name)
data = (ROOT / 'packages' / name).read_bytes()
entry = {'version': version, 'versionCode': code, 'url': f'packages/{name}', 'size': len(data), 'sha256': hashlib.sha256(data).hexdigest(),
         'ihu': [v.strip() for v in conf.get('IHU', '3.2').split(',')]}

path = ROOT / 'spappstore.json'
store = json.loads(path.read_text()) if path.exists() else {'format': 1, 'name': 'sensusLLM', 'apps': []}
old = next((a for a in store['apps'] if a['id'] == pid), None)
versions = []
if old:
    if old['versionCode'] > code: sys.exit(f'the store has a newer {old["version"]} ({old["versionCode"]})')
    prior = {k: old[k] for k in ('version', 'versionCode', 'url', 'size', 'sha256', 'ihu')}
    versions = [v for v in [prior, *old.get('versions', [])] if v['versionCode'] != code]
app = {'id': pid, 'name': conf['ApplicationName'], **{k: entry[k] for k in ('version', 'versionCode')}, 'summary': conf['Summary'], 'author': conf['Author'],
       **{k: entry[k] for k in ('url', 'size', 'sha256', 'ihu')}, 'versions': versions}
store['apps'] = [app] + [a for a in store['apps'] if a['id'] != pid]
path.write_text(json.dumps(store, indent=2, ensure_ascii=False) + '\n')
print(f'{conf["ApplicationName"]} {version} ({code}): packages/{name}, {len(data)} bytes, sha256 {entry["sha256"]}')
