#!/usr/bin/env python3
"""Exercise fresh keyed Docker onboarding without AI credentials or real data.

Owns a new disposable container/storage directory; never targets an existing app.
Requires Docker and the pinned Playwright harness used by CI.
"""
import argparse
import json
import os
from pathlib import Path
import secrets
import subprocess
import tempfile
import time
import urllib.request

from playwright.sync_api import sync_playwright


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--image', required=True)
    args = parser.parse_args()
    name = 'decompquest-setup-' + secrets.token_hex(6)
    key = secrets.token_hex(32)
    with tempfile.TemporaryDirectory(prefix='decompquest-docker-setup-') as scratch:
        data = Path(scratch)
        (data / 'config.json').write_text(json.dumps({
            'setupDone': False, 'linkSecret': key, 'remoteMode': 'off',
            'workDir': '/data/work', 'shareStats': False,
        }))
        try:
            subprocess.run([
                'docker', 'run', '-d', '--name', name,
                '-p', '127.0.0.1::6420', '-v', f'{data}:/data',
                '-e', 'HTTP_PROXY=http://127.0.0.1:9',
                '-e', 'HTTPS_PROXY=http://127.0.0.1:9', '-e', 'NO_PROXY=',
                args.image,
            ], check=True, stdout=subprocess.DEVNULL)
            address = subprocess.check_output(['docker', 'port', name, '6420/tcp'], text=True).strip()
            base = 'http://' + address
            opener = urllib.request.build_opener(urllib.request.ProxyHandler({}))
            for attempt in range(100):
                try:
                    with opener.open(base + '/api/ping', timeout=1) as response:
                        assert response.status == 200
                    break
                except (OSError, AssertionError):
                    if attempt == 99:
                        raise
                    time.sleep(.1)
            with sync_playwright() as playwright:
                browser = playwright.chromium.launch()
                try:
                    for width in (1280, 390):
                        context = browser.new_context(viewport={'width': width, 'height': 900})
                        page = context.new_page()
                        errors = []
                        page.on('pageerror', lambda error: errors.append(str(error)))
                        page.goto(base, wait_until='networkidle')
                        assert page.evaluate('S.isRemote && !S.canConfigure && !S.config.setupDone')
                        assert page.locator('.wiz').count() == 0, 'anonymous network viewer entered setup'
                        response = page.request.post(base + '/api/config', data={'setupDone': True}, headers={'X-SC': '1'})
                        assert response.status == 403
                        page.goto(base + '/?k=' + key, wait_until='networkidle')
                        assert page.evaluate('S.isRemote && S.canConfigure && !S.config.setupDone')
                        assert page.locator('.wiz').count() == 1, 'keyed Docker owner cannot enter fresh setup'
                        assert page.get_by_role('heading', name='Help bring classic games back').is_visible()
                        page.get_by_role('button', name='Find my games').click()
                        assert page.get_by_role('heading', name='Where are your games?').is_visible()
                        assert page.locator('#library-path').is_visible(), 'a network browser types the folder, no picker opens on the server'
                        page.evaluate("go('ai')")
                        page.wait_for_function('W.provider')
                        assert page.get_by_role('heading', name='Which AI do you have?').is_visible()
                        assert page.locator('[data-act="install"], [data-act="login"]').count() > 0
                        page.reload(wait_until='networkidle')
                        assert page.locator('.wiz').count() == 1, 'key cookie did not survive reload'
                        assert not errors, errors
                        context.close()
                        print(f'PASS {width}px fresh Docker: anonymous refused; keyed setup, provider screen and reload work')
                finally:
                    browser.close()
        finally:
            # Only the uniquely named test container is removed; original services are never touched.
            try:
                # The real entrypoint owns /data as UID 1000. Hosted runners may
                # use another UID; give this test-owned mount back before the
                # TemporaryDirectory cleanup, without weakening its permissions.
                subprocess.run(['docker', 'exec', '--user', '0', name, 'chown', '-R',
                                f'{os.getuid()}:{os.getgid()}', '/data'], check=True)
            finally:
                subprocess.run(['docker', 'rm', '-f', name], stdout=subprocess.DEVNULL, check=True)


if __name__ == '__main__':
    main()
