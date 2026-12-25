# The team file: decompquest.json

A game project joins DecompQuest with one small file in its own repository. Only people who can change the repository can add it, so the file is the team's agreement. [Fill it in on this page](https://decompquest.com/add.html), or write it by hand.

## Where it goes

Name it `decompquest.json` and put it in the top folder of the default branch. A file on another branch, in a fork or in a pull request does not count. The `repo` entry has to name the repository the file is in, so a copied file agrees to nothing.

```
{
  "$schema": "https://decompquest.com/decompquest.schema.json",
  "schema": 1,
  "repo": "your-team/your-project",
  "acceptsAI": true,
  "noGameFiles": true,
  "contact": "your-github-name",
  "maxOpen": 3,
  "batch": 3,
  "doNotTouch": ["src/dolphin/"]
}
```

## Entries you need

- `schema`: always `1`.
- `repo`: your repository, as `owner/name`.
- `acceptsAI`: `true` if you take pull requests that AI helped write from people outside your team. `false` means nobody may send you DecompQuest work, and we never list the project.
- `noGameFiles`: has to be `true`. It says that the repository holds no files from the original game.
- `contact`: a GitHub account on your team we can ask when something about the listing is unclear.

## Limits

- `maxOpen`: open DecompQuest pull requests at once, from all users together. 0 to 10, normally 3. With 0, finished work waits on people's computers.
- `batch`: functions in one pull request. 1 to 50, normally 3.
- `paused`: `true` stops all sending. `pauseReason` is one line that people see.

## How work reaches you

- `version`: the folder in `config/` people should work on. Only needed if you have several.
- `targetBranch`: the branch that pull requests go to. Leave it out for your default branch.
- `branchPrefix`: how branch names start: one lowercase word and a slash, such as `unit/`. Normally `decompquest/`.
- `pullTitle`: the title of pull requests. `{file}` and `{count}` are filled in.
- `claim`: `none`, or `issue` if people have to open an issue for a file first. `claimTitle` is the title of that issue and has to contain `{file}`. DecompQuest cannot open claim issues yet. Until it can, such a project waits under "Coming later".
- `doNotTouch`: up to 30 files, folders or patterns that nobody's AI is given work in, such as `src/dolphin/` or `src/*/gen_*.c`.
- `aiConditions`: one line that people see before they start.
- `rules`: up to 10 short wishes for a pull request, such as "Say which tool you used". People see them. The app does not check them.
- `extraCheck`: a command that work has to pass, besides the normal build. DecompQuest never runs a command it was sent. A person adds the check to the app first, and until then the project waits under "Coming later".
- `progressUrl`: a public progress page, if it is not on decomp.dev.

A mistake in the file, or an entry we do not know, counts as no agreement until it is fixed. That way a misspelled `paused` never means "go on". An editor that knows JSON schemas can check it against [the published schema](https://decompquest.com/decompquest.schema.json).

## Changing your mind

Change the file, and the new limits count. Set `paused` to `true` or delete the file, and sending stops: the app reads your file again before it sends anything, and never relies on an answer older than one hour. Pull requests that are already open stay open. Close them if you do not want them.

If you rename the repository, change `repo` in the file too. Until then nothing is sent.

## What we check before people can work on it

Everything comes from your repository. Nothing typed on our page is trusted.

- The file is valid, and your documents do not say the opposite about AI.
- The repository is public, not archived, and no file looks like the game itself.
- It is a GameCube or Wii project on the public decomp-toolkit template, with the original program's checksum.
- The build scripts are safe to run on other people's computers. This is the strict part.

Your build scripts run on every helper's computer. So a project can be worked on without a person looking only if every template script in `tools/` is identical to a published version, and `configure.py` differs from the template only in settings: game versions, compiler flags, file lists, simple helper functions that return those. Anything else waits under "Coming later", with the reason, until a person has read the scripts.

## When your build scripts change later

People build one exact commit of your project: the newest one whose build scripts are checked. Normal progress moves that commit along by itself, usually within a few hours. If a commit changes the build scripts, people stay on the last checked one until the new scripts are looked at. Your status page says so.

## For people without JavaScript

Add the file, then [open an issue](https://github.com/brendongl/decompquest/issues/new?title=Add+a+project) with the address of your repository.
