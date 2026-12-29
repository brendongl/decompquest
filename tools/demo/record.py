#!/usr/bin/env python3
"""Record the AI answers used by the one-minute demo.

For each piece the AI sees only the original machine code in words, never the C source, and answers.
The demo compiler checks the answer. If a byte is wrong, the AI sees the comparison and tries again.
Everything it wrote is saved as it came, misses included. Uses the official `claude` command.

  python3 tools/demo/record.py --model claude-haiku-5-5 [--only NAME]
"""
import argparse
import datetime
import json
from pathlib import Path
import re
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
OUT = ROOT / "app/demo/answers.json"
MODELS = {"claude-haiku-5-5": "Claude Haiku 5.5", "claude-sonnet-5-6": "Claude Sonnet 5.6"}

# Order of play: what the viewer sees come alive, and the shape of the function.
PIECES = [
    ("roof_height", "Rooftops", "Build the rooftops", "Rooftops appear", "int roof_height(int x)"),
    ("hero_frame", "Dot", "Draw Dot, the kettle", "Dot appears", "int hero_frame(int time)"),
    ("walk_on", "Walking", "Get Dot walking", "The town rolls by", "void walk_on(void)"),
    ("fall_and_land", "Falling", "Let Dot fall and land", "Dot has weight", "void fall_and_land(void)"),
    ("chimney_at", "Chimneys", "Put up the chimneys", "Chimneys to hop over", "int chimney_at(int x)"),
    ("hop", "Hop", "Teach Dot to hop", "Dot can hop", "void hop(void)"),
    ("steam_size", "Steam", "Puff some steam", "Steam on every hop", "int steam_size(int age)"),
    ("sky_color", "Sky", "Paint the evening sky", "The sky lights up", "int sky_color(int row)"),
    ("star_at", "Stars", "Hang the stars", "Stars come out", "int star_at(int x, int y)"),
    ("sugar_at", "Sugar", "Scatter the sugar cubes", "Sugar to collect", "int sugar_at(int x)"),
    ("touching", "Catching", "Let Dot catch the sugar", "Dot picks up sugar", "int touching(int dx, int dy)"),
    ("add_score", "Score", "Count the score", "The score counts", "void add_score(void)"),
    ("window_lit", "Windows", "Switch on the windows", "Lights in the windows", "int window_lit(int x, int floor, int time)"),
    ("paint", "Colours", "Bring back the colours", "Full colour", "int paint(int part)"),
]

RULES = """You are rebuilding the C source of one small function from a game, so that a simple non-optimising
compiler turns your C into exactly the same machine code, byte for byte.

The compiler accepts only this C: int variables, parameters, the game variables listed below, numbers,
+ - * / % & | ^ << >> comparisons ! && || ?: , assignment (= += ++ and so on), if, else, while, return.
Parameters arrive in r0, r1, r2... Local variables take the next registers in the order they are declared.
Temporary values use the registers after those. The answer is returned in r0.
Colours are easier to read as hexadecimal.
Game variables: scroll, hero_y, speed, on_roof, button, ground, score, streak, steam.

Function: {proto}
Its original machine code (number: bytes, then what it does):
{listing}
Reply with the whole C function only, nicely formatted, without comments, in one ```c block."""

AGAIN = """

Your earlier answer was:
{code}
It is {percent}. Comparison (x marks a difference; left original, right yours):
{report}
Fix it."""


def go(*args, stdin=None):
    return subprocess.run(["go", "run", "./tools/demo", *args], cwd=ROOT, input=stdin, text=True,
                          capture_output=True, check=True).stdout


def ask(model, prompt):
    with tempfile.TemporaryDirectory() as empty:  # no project files or instructions in view
        raw = subprocess.run(["claude", "-p", "--model", model, "--tools", ""], cwd=empty, input=prompt,
                             text=True, capture_output=True, check=True, timeout=300).stdout
    return {"code": re.search(r"```c?\n(.*?)```", raw, re.S).group(1).strip() + "\n"}


def piece(name, short, title, effect, tries):
    return {"id": name, "short": short, "title": title, "effect": effect, "tries": [{"code": t["code"]} for t in tries]}


def main():
    args = argparse.ArgumentParser()
    args.add_argument("--model", default="claude-haiku-5-5", choices=MODELS)
    args.add_argument("--only")
    opts = args.parse_args()
    old = {p["id"]: p for p in json.loads(OUT.read_text())["pieces"]}
    pieces = []
    for name, short, title, effect, proto in PIECES:
        if opts.only and opts.only != name:
            if name in old:
                pieces.append(piece(name, short, title, effect, old[name]["tries"]))
            continue
        prompt = RULES.format(proto=proto, listing=go("listing", name))
        tries, extra = [], ""
        while len(tries) < 5:
            answer = ask(opts.model, prompt + extra)
            tries.append(answer)
            report = go("try", name, stdin=answer["code"])
            print(name, len(tries), report.splitlines()[0], flush=True)
            if report.startswith("100%"):
                break
            head, _, rows = report.partition("\n")
            extra = AGAIN.format(code=answer["code"], percent=head, report=rows)
        else:
            raise SystemExit(f"{name}: no match in 5 tries")
        pieces.append(piece(name, short, title, effect, tries))
    OUT.write_text(json.dumps({"model": MODELS[opts.model], "recorded": datetime.date.today().isoformat(),
                               "pieces": pieces}, indent=1) + "\n")


if __name__ == "__main__":
    main()
