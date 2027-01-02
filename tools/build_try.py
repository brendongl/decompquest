#!/usr/bin/env python3
"""Build the website's "Try it in your browser" page: the app's own demo, with its compiler built for the browser.

  python3 tools/build_try.py --out _site/try

With Node installed it also runs the result: every recorded answer that should match must match.
"""

from __future__ import annotations

import argparse
import os
import shutil
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
APP = ROOT / "webui/static"
FROM_APP = ("app.css", "demo.css", "demo.js", "dq.js", "icon.svg")
CHECK = """
require(process.argv[1] + '/wasm_exec.js');
const go = new Go();
WebAssembly.instantiate(require('fs').readFileSync(process.argv[1] + '/demo.wasm'), go.importObject).then(({ instance }) => {
  go.run(instance);
  const game = JSON.parse(dqDemoLoad());
  const bad = game.pieces.filter(p => !JSON.parse(dqDemoCheck(p.id, p.tries[p.tries.length - 1].code)).ok);
  const wrong = JSON.parse(dqDemoCheck(game.pieces[0].id, 'int x( {'));
  if (!game.pieces.length || bad.length || wrong.ok || !wrong.error) { console.error('not matching:', bad.map(p => p.id), wrong); process.exit(1); }
  console.log(`${game.pieces.length} pieces match in the browser build`);
  process.exit(0);
});
"""


def static(out: Path) -> None:
    out.mkdir(parents=True, exist_ok=True)
    for name in FROM_APP:
        shutil.copy(APP / name, out / name)
    shutil.copytree(APP / "fonts", out / "fonts", dirs_exist_ok=True)
    for path in (ROOT / "site/try").iterdir():
        shutil.copy(path, out / path.name)


def compiler(out: Path) -> None:
    subprocess.run(["go", "build", "-trimpath", "-ldflags=-s -w", "-buildvcs=false", "-o", str(out / "demo.wasm"), "./app/demo/web"],
                   cwd=ROOT, check=True, env={**os.environ, "GOOS": "js", "GOARCH": "wasm"})
    goroot = Path(subprocess.run(["go", "env", "GOROOT"], cwd=ROOT, check=True, capture_output=True, text=True).stdout.strip())
    glue = next(p for p in (goroot / "lib/wasm/wasm_exec.js", goroot / "misc/wasm/wasm_exec.js") if p.exists())
    shutil.copy(glue, out / "wasm_exec.js")


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", type=Path, required=True)
    out = parser.parse_args().out.resolve()
    static(out)
    compiler(out)
    if shutil.which("node"):
        subprocess.run(["node", "-e", CHECK, "--", str(out)], check=True)
    print(f"{out}: {(out / 'demo.wasm').stat().st_size / 1e6:.1f} MB compiler")


if __name__ == "__main__":
    main()
