import sys, asyncio
from playwright.async_api import async_playwright
async def main():
    async with async_playwright() as p:
        b = await p.chromium.launch()
        pg = await b.new_page(device_scale_factor=2, viewport={"width":1600,"height":900})
        for n in sys.argv[1:]:
            await pg.goto(f"file://{__import__('os').getcwd()}/{n}.html"); await pg.wait_for_timeout(1200)
            await pg.locator(".frame").first.screenshot(path=f"{n}.png")
        await b.close()
asyncio.run(main())
