# NYOR Network Manager

Portable Windows (64-bit) network manager for gamers. Single EXE, AMOLED-black interface.

- Automatic game detection (60+ popular games) and custom games
- Click-through in-game overlay with live download/upload, ping, jitter, packet loss, FPS and available hardware sensors (Ctrl+Shift+O toggles visibility)
- Configurable overlay corners, compact/expanded layouts, opacity and metric visibility, with per-game layout/corner overrides
- Network Diagnostics with separate auto-detected gateway and Internet ping history, packet loss/jitter summaries, on-demand DNS lookup and bounded Windows traceroute
- Live CPU and RAM monitoring, configurable sustained performance alerts, read-only Windows Defender/firewall status, and a guarded background-app manager
- Local per-game session history with 5-second metric samples, full-session averages/min/max, performance alert events, and CSV export
- Foreground-aware per-game profiles for NYOR download behavior, process priority and overlay appearance, with deterministic fallback when the active process cannot be identified
- Auto / Gaming / Normal modes
- Live bandwidth, ping, jitter and packet loss
- Built-in download manager with pause/resume; speed limit or pause while gaming, restored automatically
- System tray, optional start with Windows, local settings (`NYOR-Data` next to the EXE)
- Automatic in-app updates: checks GitHub Releases hourly, verifies SHA-256, installs when games and downloads are idle, then restarts NYOR
- Automatic GitHub Releases for every app-code update merged into `main` (versioned EXE + SHA-256 asset)

## Download
Get `NYOR-Network-Manager.exe` from the [latest release](../../releases/latest). The EXE is unsigned, so Windows SmartScreen may warn: *More info → Run anyway*.

## Build
Requires Go 1.24+ only (standard library, no third-party modules).

    ./build.sh 1.1.0

## Automatic updates and releases
Merge an app-code update into `main`. GitHub Actions runs the Go tests, builds the Windows EXE,
calculates its SHA-256 checksum, increments the patch version, and publishes a GitHub Release
with both required assets and generated release notes.

Installed copies check for updates at startup and hourly when **Automatic updates** is enabled.
A newer release is downloaded and verified inside NYOR, then installed automatically when no
detected game or NYOR download is active. NYOR restarts itself after installation. Users do not
need to manually download or replace the EXE.

Use Settings → Check now to check manually. Turn off **Automatic updates** to keep manual control.
A release missing either the EXE or its checksum is refused by the updater. After a verified replacement has started successfully, NYOR removes its own adjacent `.old` backup and stale `.new` staging file. The previous EXE backup is kept until that successful restart; unrelated installers and release downloads are not deleted.

The game overlay is a separate, click-through Windows window (no game injection or graphics hooks). It follows the foreground detected game and is most reliable in borderless-windowed mode; exclusive fullscreen can prevent third-party overlays from appearing. Press Ctrl+Shift+O to hide or show it while a game is active.

Overlay appearance is configurable in Settings: choose a corner on the foreground game's monitor, compact or expanded layout, opacity, and whether network or hardware rows are visible. Per-game profiles can override the global corner and layout. The overlay remains click-through and the Ctrl+Shift+O shortcut is unchanged.

Network Diagnostics compares the auto-discovered IPv4 default gateway with the configured Internet ping target. Gateway probes run every two seconds and route discovery refreshes every 30 seconds. DNS lookup uses the Windows-configured resolver; traceroute runs only when requested, is limited to 12 hops, and has a 14-second timeout. These diagnostics are read-only and do not alter DNS, routes, firewall rules or router settings.

The Performance & Health tab reads CPU load and physical memory directly from Windows, reports Defender and firewall state without changing security settings, and lists background applications by memory use. End Task is a user-confirmed action; Windows-critical processes, NYOR and configured games are protected. Defender/firewall status is shown as unknown if Windows cannot provide it.

Per-game profiles can override NYOR's own download pause/limit, Above Normal process-priority behavior and overlay layout/corner for selected game executables. NYOR chooses the profile for the executable that owns the foreground game window, so switching between two detected games or an emulator switches the active profile. Profile priority boosts target only the selected executable's processes, and original process priorities are restored when the active profile changes. If the foreground process is not a detected game or has no configured profile, NYOR falls back to the first matching profile in sorted executable order. FPS, GPU utilization and hardware temperatures are not read by the basic Windows counters; use a supported sensor tool such as RTSS or HWiNFO for those metrics.

Performance alerts can be configured in Performance & Health. CPU and memory alerts use Windows system counters; CPU/GPU temperature alerts require valid, fresh HWiNFO CSV readings; low-FPS alerts require RTSS FPS data; Internet latency and packet-loss alerts require at least 10 ping samples. Alerts trigger only after 15 seconds beyond a configured threshold and clear after readings recover for 8 seconds. Missing sensors never generate guessed values.

Game session history appears in Performance & Health. NYOR records detected game-process sessions every five seconds; when Windows can identify the foreground game process, that executable names the session. If foreground identification is unavailable, NYOR keeps the last detected game while it remains running or uses a deterministic detected-game fallback. Emulator sessions are named after the detected emulator executable, not the mobile title running inside it. Samples include CPU/RAM use, FPS/frame time and lows, Internet and gateway latency/loss, available CPU/GPU sensor readings, bandwidth, and performance alert events. The history stays in `NYOR-Data/game-sessions.json`, keeps up to 30 sessions, at most 360 samples per session and 6,000 timeline samples total (newer samples are retained first), and maintains whole-session averages/minimums/maximums. Missing RTSS or HWiNFO readings remain unavailable. Sessions that were active when NYOR unexpectedly closed are marked interrupted using their last saved sample time. Use **Export CSV** to export the retained timeline for spreadsheet analysis.

Speed limiting applies to NYOR's own downloads; it does not throttle other programs.


## Game hardware sensors

The Performance & Health tab and in-game overlay can show optional hardware and frame-rate telemetry:

- **RTSS:** NYOR opens `RTSSSharedMemoryV2` with read-only access and matches the detected foreground game PID. RTSS must be running and must be able to hook the game. FPS and frame time are shown only when RTSS has valid measurements; RTSS benchmark/statistics mode and a compatible RTSS version may be required for 1% and 0.1% lows.
- **HWiNFO:** In HWiNFO Sensors, enable CSV logging (the green `+` logging control), select the CPU temperature, GPU temperature and GPU load sensors, and leave logging active while gaming. In NYOR → Performance & Health → Gaming hardware sensors, select the generated CSV file with **Browse**. NYOR reads a bounded portion of the log and hides values when the file has not been updated for 15 seconds. NYOR does not start or change HWiNFO logging.

NYOR uses HWiNFO's CSV export rather than its shared-memory interface so the public-source repository does not include HWiNFO's restricted shared-memory interface implementation. RTSS integration is read-only and does not write OSD slots or change RTSS settings. Missing or unsupported sensors are shown as unavailable rather than estimated.
