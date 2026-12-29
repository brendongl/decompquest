"""Screenshot every wizard step + dashboard (desktop & phone) of a running DecompQuest instance.
usage: python tools/shots.py http://127.0.0.1:6421/ outdir [wizard|dash|all]"""
import asyncio, sys, os
from playwright.async_api import async_playwright
base, out = sys.argv[1], sys.argv[2]
what = sys.argv[3] if len(sys.argv) > 3 else 'all'
os.makedirs(out, exist_ok=True)
async def main():
    async with async_playwright() as p:
        b = await p.chromium.launch()
        if what in ('wizard', 'all'):
            pg = await b.new_page(device_scale_factor=2, viewport={"width": 820, "height": 900})
            await pg.goto(base); await pg.wait_for_timeout(1500)
            for i, n in enumerate(['first', 'find', 'list', 'none', 'later', 'ai', 'limits']):
                await pg.evaluate("name => { W.trail = []; return go(name); }", n)
                await pg.wait_for_timeout(1200)
                await pg.screenshot(path=f"{out}/w{i + 1}-{n}.png", full_page=True)
            await pg.close()
        if what in ('dash', 'all'):
            for n, vp in (('dash-desktop', {"width": 1440, "height": 1000}), ('dash-phone', {"width": 390, "height": 844})):
                pg = await b.new_page(device_scale_factor=2, viewport=vp)
                await pg.goto(base); await pg.wait_for_timeout(1800)
                await pg.screenshot(path=f"{out}/{n}.png", full_page=(n == 'dash-desktop'))
                await pg.close()
        await b.close()
asyncio.run(main())
