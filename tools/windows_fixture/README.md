# Windows test game

An original, tiny GameCube program used to test the whole build-and-check path without any real game.

- `overlay/` is laid over a pinned copy of [encounter/dtk-template](https://github.com/encounter/dtk-template)
  (CC0-1.0), the template the real GameCube and Wii projects use. `overlay/configure.py` is that template's file
  with this game's name and object list. `overlay/src/score.c` starts with two functions that do not match.
- `solution/score.c` is the source `game.hex` was compiled from. `game.hex` is the finished 800-byte program (a
  `.dol`), written as text. Every byte comes from the C files here; nothing is taken from a game or an SDK.
- `stubai/` stands in for the AI tool. It types prepared answers, some wrong on purpose. It is not an AI.

The compilers are not stored here. The template downloads them during the test, exactly as it does on a user's PC.
