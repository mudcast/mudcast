"""Run from repository root. Pipe stdout over ssh -T to sudo -n /usr/local/sbin/mc-ui."""
import hashlib
from pathlib import Path
import sys

out = sys.stdout.buffer
out.write(b'publish\n')
for root in ('web', 'packages'):
    for f in sorted((Path('dist') / root).rglob('*')):
        if f.is_symlink():
            sys.exit('Unexpected symlink')
        if not f.is_file() or f.is_relative_to('dist/web/downloads'):
            continue
        data = f.read_bytes()
        out.write(f'{f.relative_to("dist")} {len(data)} {hashlib.sha256(data).hexdigest()}\n'.encode())
        out.write(data)
out.write(b'end\n')
