# NYOR Network Manager

Portable Windows (64-bit) network manager for gamers. Single EXE, AMOLED-black interface.

- Automatic game detection (60+ popular games) and custom games
- Click-through in-game overlay with live download/upload, ping, jitter and packet loss (Ctrl+Shift+O toggles visibility)
- Auto / Gaming / Normal modes
- Live bandwidth, ping, jitter and packet loss
- Built-in download manager with pause/resume; speed limit or pause while gaming, restored automatically
- System tray, optional start with Windows, local settings (`NYOR-Data` next to the EXE)
- Built-in updater (checks this repo's Releases, verifies SHA-256, one click to update)

## Download
Get `NYOR-Network-Manager.exe` from the [latest release](../../releases/latest). The EXE is unsigned, so Windows SmartScreen may warn: *More info → Run anyway*.

## Build
Requires Go 1.24+ only (standard library, no third-party modules).

    ./build.sh 1.1.0

## Releasing an update
Run `./build.sh X.Y.Z`, then create a GitHub release tagged `vX.Y.Z` and attach **both**
`NYOR-Network-Manager.exe` and `NYOR-Network-Manager.exe.sha256`. Installed copies detect it
within 6 hours (or via Settings → Check now). A release missing either file is refused by the app.

The game overlay is a separate, click-through Windows window (no game injection or graphics hooks). It follows the foreground detected game and is most reliable in borderless-windowed mode; exclusive fullscreen can prevent third-party overlays from appearing. Press Ctrl+Shift+O to hide or show it while a game is active.

Speed limiting applies to NYOR's own downloads; it does not throttle other programs.
