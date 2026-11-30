"""Write a demo config+state into a data dir so the dashboard can be screenshotted like the mockups."""
import json, sys, datetime as dt, os
d = sys.argv[1]
now = dt.datetime.now(dt.timezone.utc)
iso = lambda x: x.isoformat().replace('+00:00', 'Z')
cfg = json.load(open(f"{d}/config.json")) if os.path.exists(f"{d}/config.json") else {}
cfg.update({"setupDone": True, "shiftActive": True, "nickname": "NightOwl_7K3Q", "provider": "claude", "reservePct": 25, "idleMinutes": 30,
            "projects": [{"id": "fsa", "enabled": True, "gameOk": True, "gameFile": "fsa.iso"}, {"id": "pikmin2", "enabled": False, "gameOk": True, "gameFile": "pikmin2.iso"}],
            "remoteMode": "off"})
json.dump(cfg, open(f"{d}/config.json", "w"), indent=1)
P = lambda i, proj, title, emoji, st, m, gain, days: {"id": i, "project": proj, "unit": "u", "source": "src/x.c", "function": "fn", "pretty": "fn",
    "title": title, "emoji": emoji, "size": 100, "startMatch": 50, "match": m, "gainPct": gain, "status": st, "attempts": 1, "note": "AI tried 9 approaches; we'll retry after other pieces" if st == 'tricky' else "",
    "started": iso(now - dt.timedelta(days=days)), "updated": iso(now - dt.timedelta(days=days)), "costUsd": 0}
pieces = [P("a", "fsa", "Teaching the game how Link's sword swing works", "🗡️", "accepted", 100, 0.04, 2),
          P("b", "pikmin2", "How Pikmin decide to follow the captain", "🌸", "sent", 100, 0.03, 1),
          P("c", "pikmin2", "Save-file loading screen", "🧩", "tricky", 38, 0.05, 0.5),
          P("d", "fsa", "Rebuilding the shop menu: prices & buying", "🛒", "working", 72, 0.06, 0)]
st = {"pieces": pieces, "weeklyPct": 30.75, "resetAt": iso(now + dt.timedelta(days=2, hours=6)), "shiftStart": iso(now - dt.timedelta(hours=1)),
      "tried": {}, "projectPct": {"fsa": 65.2, "pikmin2": 61.0}, "projectCode": {}}
json.dump(st, open(f"{d}/state.json", "w"), indent=1)
