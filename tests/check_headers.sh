#!/usr/bin/env bash
# © 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
# SPDX-License-Identifier: MIT
#
# Licensed under the MIT License. See LICENSE in the repository root.
# https://ayode.institute

set -euo pipefail
project_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)
python3 - "$project_dir" <<'PY'
from pathlib import Path
import sys
root = Path(sys.argv[1])
notice = """© 2024–2026 ĀYŌDÈ: Organization for the Advancement of Youth through Opportunities in Digital Education.
SPDX-License-Identifier: MIT

Licensed under the MIT License. See LICENSE in the repository root.
https://ayode.institute"""
formats = {'.go': '//', '.sh': '#', '.yaml': '#', '.yml': '#', '.sql': '--',
           '.ts': '//', '.js': '//', '.css': '/*', '.scss': '/*', '.md': '<!--'}
errors = []
count = 0
for path in root.rglob('*'):
    relative = path.relative_to(root)
    if any(part in {'.git', 'bin', 'vendor', 'node_modules'} for part in relative.parts):
        continue
    if not path.is_file() or path.suffix not in formats:
        continue
    count += 1
    text = path.read_text()
    if path.suffix == '.sh' and text.startswith('#!'):
        text = text.partition('\n')[2]
    prefix = formats[path.suffix]
    if prefix in {'<!--', '/*'}:
        suffix = '-->' if prefix == '<!--' else '*/'
        header = prefix + '\n' + notice + '\n' + suffix + '\n'
    else:
        header = '\n'.join(prefix + (' ' + line if line else '') for line in notice.splitlines()) + '\n'
    if not text.startswith(header):
        errors.append(f'{relative}: missing or incorrect public MIT header')
license_text = (root / 'LICENSE').read_text()
for required in ['MIT License', 'Copyright (c) 2024–2026 ĀYŌDÈ:',
                 'Permission is hereby granted, free of charge',
                 'THE SOFTWARE IS PROVIDED "AS IS"', 'SOFTWARE.']:
    if required not in license_text:
        errors.append(f'LICENSE: missing {required!r}')
if errors:
    sys.exit('\n'.join(errors))
print(f'PASS: public MIT headers in {count} source files and root license')
PY
