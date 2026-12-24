# Sky Stat Editor

A Windows app for changing the permanent stat bonuses in your saves for the Steam version of *Trails in the Sky 1st Chapter*. It is a single `.exe` with nothing to install.

For each of the eight party members you can set:

- HP, STR, DEF, ATS and ADF, which normally come from droplets and elixirs
- SPD, ACC, CRT, EVA and AEV, which normally come from cooking dishes for the first time

The app shows the total each change leads to, with level, gear and quartz included, so you know what the status screen will say.

## Use it

1. Close the game.
2. Run `SkyStatEditor.exe`. It finds the game and your saves, or asks for their folders.
3. Pick a save, click a character and move the sliders.
4. Choose **Save changes**, then load that save in the game.

**Restore original** puts back the exact file the game saved.

## Good to know

- The first time you change a save, the app keeps a copy of the whole save folder. Settings has a button that opens the backups.
- CRT and AEV are percentages. At 100, every attack and craft that lands is critical, and enemy arts miss unless they can't be dodged.
- The enemy's ACC is taken off your EVA, and what is left is your chance to dodge. Your ACC works against the enemy's EVA in the same way.
- Your wait between turns is divided by SPD, so twice the SPD means half the wait.
- The game limits each bonus to 99,999 for HP, 9,999 for STR, DEF, ATS and ADF, and 999 for the rest. Totals have the same limits, except AEV.
- Sliders stop at useful values. Type a higher number in the box if you need one.
- Characters who haven't joined yet keep their bonuses when they do.
- Cooking also raises HP, STR, DEF, ATS and ADF. The game keeps that share separate from the droplets. The app counts it in the totals but does not change it.
- If the game saves over a slot you edited, the new save counts as an original from then on. It still has your bonuses if you were playing from the edited save.
- Steam Cloud treats an edited save like any other newer save.
- Built against game version 1.06.3. The app works out HP, STR, DEF, ATS and ADF the way the game does and compares them with your save. If nothing matches, it refuses to edit, so a different game version can't quietly break a save.
- The app is not signed, so Windows may show an "unknown publisher" warning.
- Settings and backups are kept in `%APPDATA%\SkyStatEditor`.

## Build it

You need Go 1.22 or newer.

```
go test ./...
go build -trimpath -ldflags "-s -w -H windowsgui" -o SkyStatEditor.exe .
```

GitHub Actions builds every push to `main`. Pushing a tag such as `v1.0.0` also publishes a release with the `.exe` attached.

## How it works

- `save.go` reads and writes saves, and handles backups. A save's `user.dat` is one zstd frame with a checksum inside. Character records start at `0x1022F0`. In each record, the droplet bonuses are at `0x9C` to `0xAC`, and the cooking bonuses at `0xEC` to `0xFC` and `0x108` to `0x118`.
- `game.go` reads levels, gear and quartz from the game's own tables and works out the totals. The game stores totals in the save and only recalculates them when something changes, so the app updates them too.
- `main.go` serves the interface on a random localhost port, protected by a token that changes on every run, and opens it in an Edge or Chrome app window.
- `ui/` is plain HTML, CSS and JavaScript.

To work on it without opening a window, set `SKYSTAT_NOOPEN=1` and open the address it prints. Set `SKYSTAT_GAME` and `SKYSTAT_SAVES` to use copies of the game and savedata folders. With both set, `go test` also checks every save in there, without changing it.

## License

The code is under the [MIT License](LICENSE). The [compress](https://github.com/klauspost/compress) library, Go itself and the Alegreya fonts have their own licenses, in [ui/licenses.txt](ui/licenses.txt).

This is an unofficial fan tool, not affiliated with Nihon Falcom or the game's publishers. It contains no game files.
