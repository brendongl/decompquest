"""Screenshot every wizard step + dashboard (desktop & phone) of a running Spare Cycles instance.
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
            names = ['w1-welcome', 'w2-ai', 'w3-computer', 'w4-games', 'w5-files', 'w6-handin']
            for i, n in enumerate(names):
                await pg.wait_for_timeout(1200)
                await pg.screenshot(path=f"{out}/{n}.png", full_page=True)
                if i == 3:  # games: select first supported then continue via savegames
                    await pg.evaluate("document.querySelector('[data-act=savegames]') && document.querySelector('[data-act=savegames]').removeAttribute('disabled')")
                    await pg.click('[data-act=savegames]')
                else:
                    await pg.evaluate("document.querySelector('.foot .btn:last-child').removeAttribute('disabled')")
                    await pg.click('.foot .btn:last-child')
            await pg.close()
        if what in ('dash', 'all'):
            for n, vp in (('dash-desktop', {"width": 1440, "height": 1000}), ('dash-phone', {"width": 390, "height": 844})):
                pg = await b.new_page(device_scale_factor=2, viewport=vp)
                await pg.goto(base); await pg.wait_for_timeout(1800)
                await pg.screenshot(path=f"{out}/{n}.png", full_page=(n == 'dash-desktop'))
                await pg.close()
        await b.close()
asyncio.run(main())
