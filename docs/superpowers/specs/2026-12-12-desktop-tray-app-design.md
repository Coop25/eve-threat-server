# Desktop app: "Local Threat" for Windows

Date: 2026-12-12. Status: draft for approval.

## Why

Today you get Local into eve-threat-server by copying the member list in EVE
(click Local, Ctrl+A, Ctrl+C), switching to the browser and pasting. The server
already has a desktop endpoint (`POST /api/v1/scans`, see
`docs/desktop-api.md`), but nothing uses it. This is a small Windows app that
sends Local without leaving the game, with the right system attached.

What the owner asked for:

- It knows which EVE accounts are logged in, notices when one of them is in a
  copied list, and sends that list with the correct system.
- A button combo sends the clipboard to the server.
- Both can be switched on and off.
- **It has a real UI** (a window, not only a tray menu): the approved mockup is
  "A. Control window". Results stay on the scan page.

## Approaches considered

Where it lives: a **standalone app** (picked by the owner) over a feature in the
eve-maj-preview fork, which would make every upstream merge harder.

What the window shows: **A, control window** (picked by the owner) over B,
control window plus verdicts, which needs a new server API.

What it is built with (the owner left this open; my call):

- **C# / .NET 10 with WPF (chosen).** Clipboard, hotkey, tray, encryption and
  styling are all built in or one Win32 call away, WPF can match the site's
  look, and no browser engine runs next to EVE. Cost: a self-contained .exe of
  about 155 MB (compressing it to 70 MB doubled its memory use).
- Go + WebView2: smaller .exe and the site's own CSS, but Edge processes
  running beside EVE and hand-written Win32 glue.
- Tauri (Rust): small .exe, also a WebView2 window, and a second toolchain.

## Goals

- Copy Local in game and the scan page updates (or opens) within about a
  second, with the right system and character.
- No clicks in normal use once connected.
- Auto send only ever sends a list of names containing a logged-in character.
- Quiet: lives in the tray, starts with Windows if wanted.

## Non-goals

- No verdicts, overlay or threat display.
- No game memory, no input to EVE clients. Only window titles, the clipboard
  and EVE's chat log files.
- No macOS/Linux build, no self-update, no code signing (the README explains the
  SmartScreen warning).
- Non-English EVE clients: scans work, but the system may be missing.

## Anti-goals

- Sending passwords, links or chat because they contained a character name.
- Sending the wrong system. No system is better than a wrong one.
- Spamming scans, or opening a browser when the scan page is already open.

## The window

About 400 px wide, fixed width, dark, the server's color tokens
(`static/styles.css` `:root`) and bundled Barlow fonts (the TTF versions, since WPF
cannot load `.woff2`; with the license from `third_party/fonts/OFL.txt`). Custom title bar with minimize and close. Mockup:
`2026-12-12-ui-mockups/desktop-app.html` (option B in it was not picked).
Say "capsuleer", never "pilot".

**First start / not connected:** two fields, **Server address** and **Token**, and
**Connect** (changed at the owner's request: the app ships with no server in
it). The address can be a bare host, any page on the server or the endpoint.
**Connect from clipboard** stays as a shortcut for Copy for desktop app. What is
wrong with the input shows inline.

**Home:**

1. Connection: Connected / Can't reach server / Paused (token rejected or access
   removed, with a Reconnect button), the server's host, **Open scan page**.
2. Sending: switch "Send when I copy Local" and switch "Send with a hotkey"
   with the current keys. Both on by default.
3. Logged in: each detected capsuleer and their system, or "Unknown system" with
   a hint to turn on "Log chat to file" in EVE. Empty: "No EVE clients found".
4. Recent scans: the last 5 attempts since the app started: system, name count,
   capsuleer, age, and the reason when one failed. Kept in memory only.

**Settings:**

- Server: host, **Change…** (the same form; the current server stays until
  Connect), **Disconnect** (deletes the stored token from this PC; the
  Profile page is where it is revoked).
- Hotkey: **Press new keys…** captures a combination. It needs Ctrl, Alt or
  Shift plus another key, or a function key alone; Esc cancels. If Windows
  refuses it (in use), the old one stays and an inline error says so.
  Default Ctrl+Alt+L.
- App: Start with Windows (off by default; starts hidden in the tray), Closing
  hides to the tray (on), Open the scan page if it isn't open (on), Notify on
  every send (off), Clear the clipboard after sending (off).
- EVE chat logs: found / not found, the folder, **Change…**.
- App version and a link to the log folder.

**Tray icon:** left-click opens the window. Right-click: Open, the two send
switches, Open scan page, Quit. Grey when not connected or paused. A second
start of the .exe brings the running window to the front.

## How it works

### Logged-in capsuleers

Client windows are titled `EVE - <Name>`, and just `EVE` at login. Every 2
seconds, and again at the moment of a copy or hotkey, the app lists top-level
windows and keeps names from titles starting exactly `EVE - ` that belong to
`exefile.exe`. The launcher (`eve-online.exe`, "EVE Launcher") is ignored. It also
tracks which client was last in front. Verify titles and process name with a
live client first; no client was running when this was written.

### Current system

Checked against the owner's real files on 2026-12-12:

- Folder `<Documents>\EVE\logs\Chatlogs` (Documents from the known-folder API,
  since OneDrive can move it).
- Files `Local_YYYYMMDD_HHMMSS_<characterID>.txt`, UTF-16 LE. The header has
  `Listener:        <Name>`. A character's live log is the one with the newest
  timestamp in the file name.
- System: the last line matching
  `[ YYYY.MM.DD HH:MM:SS ] EVE System > Channel changed to Local : <System>`,
  with `EVE System >` directly after the timestamp so a player typing the text
  does not match. **Every line starts with a U+FEFF character**, not only the
  file; strip it.
- Files are opened with read/write/delete sharing so EVE is never blocked, and
  re-read at send time, not taken from a cache.
- EVE may write the line slightly after a jump, and a late log looks the same as
  a correct one. So every send goes out at once, and the app watches that log
  for 5 more seconds: if a new system line appears whose timestamp is at or
  before the copy, it sends the same list again with the right system. The
  first scan stays on the old system's card until it expires (my call: speed
  first, then correct). Measure the real delay on a live client.
- Known limit: if "Log chat to file" is turned off mid-session, the app cannot
  tell and keeps using the last system it saw.
- A log older than the client's process start does not count: the system is
  then unknown and the field is left out.

### Auto send

On a clipboard change (`AddClipboardFormatListener`), text is a Local copy only
if all of these hold:

- at most 5,000 lines and 256 KiB (the server's defaults);
- at least 2 names (copying only your own name is not a scan; my call);
- every non-empty trimmed line matches the server's name rule
  `^[A-Za-z0-9][A-Za-z0-9 '\-.]{1,35}$`;
- at least one line is a logged-in capsuleer (ignoring case).

The matched capsuleer is sent as `character`, with their system. If several
match, the one last in front wins. The same text for the same capsuleer **and
system** is not sent again within 5 seconds of a successful send. Known limit: a
copied fleet or corp list containing you looks the same and is sent too.

### Hotkey send

`RegisterHotKey`. Sends the clipboard without needing a logged-in capsuleer in
it, even for a single name, and not de-duplicated. The size limit and the rule
that every line must look like a name still apply (my call: corp mates in a
channel see what is sent); otherwise a notification says it is not a list of
names. Known limit: a one-word password looks like a name. `character`: a logged-in capsuleer in the
text, else the one last in front; `system` from their log. An empty clipboard
shows a notification.

Neither path ever sends text starting with `local-threat:` (connection strings).

### Sending

`{text, system?, character?, client: "eve-threat-tray/<version>"}`, 10 s timeout,
one request in flight; a newer copy replaces a waiting one. The system is sent by
name.

| Response | App does |
|---|---|
| 200, `delivered: true` | recent list; a notification only if that setting is on |
| 200, `delivered: false` | opens `url` if the setting is on and it is on the connected server's origin. Opens once, then not again until a `delivered: true` was seen or 10 minutes passed, so a loading or signed-out page never causes a tab per copy |
| 401 / 403 | notification, pause until reconnected (survives a restart) |
| 413 / 422 | notification with the server's message |
| 429 | waits `Retry-After` (2 s if missing), retries once, then drops it with a notification |
| 5xx / network error | "Can't reach server" on Home, one notification per outage, no retry |

Redirects are not followed, so the token only ever goes to the saved address.

### Connecting

The new-token panel on the server's Profile page gets a **Copy for desktop app**
button. It copies `local-threat:v1:<endpoint URL>#<token>`. The app requires
https (http only for localhost), saves it, and clears the clipboard if it still
holds the string. There is no test request; Home says "Connected" once
saved, and the first send proves it.

### Files

`%AppData%\eve-threat-tray\config.json`, token encrypted with DPAPI for the
current Windows user. `app.log` beside it, rotated at 1 MB; it never contains the
token or clipboard text. Start with Windows uses the HKCU `Run` key.

## Repo and release

- New GitHub repo `Coop25/eve-threat-tray`, branch `master`, public like the
  server's image (my call; confirmed with the owner before it is created).
- Logic with no Windows dependency (name check, Local detection, log parsing,
  connection string, send queue) in its own project with xUnit tests; the WPF
  app stays thin.
- GitHub Actions: build and test on push and PR; on a `vX.Y.Z` tag, a
  self-contained single-file win-x64 .exe and its SHA-256 on a GitHub release.
  First release v0.1.0.
- README: setup, EVE's chat log setting, what is and isn't sent, SmartScreen.

## Server change

The Copy for desktop app button (`static/profile.html`, `static/profile.js`),
a test for the string, and a README link. No API change.

## Testing

- Unit: log parsing (per-line U+FEFF, spoofed lines, several files per
  character), Local detection (real list, single name, password, URL, one bad
  line), choice of capsuleer, connection strings, and the response table
  against a fake HTTP handler.
- **First, before the app is built on them**, with the owner's EVE client
  running: window titles, process name and log delay after a jump. If no client
  is available, build on the assumptions above and check before v0.1.0.
- By hand with the owner, EVE running: window titles, copy Local on two
  clients, copy right after a jump, hotkey while EVE has focus, revoked token,
  server down.

## Left to the builder

Project layout, log polling or file watching, icon art, exact wording beyond the
above.
