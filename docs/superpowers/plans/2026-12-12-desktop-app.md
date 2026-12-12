# Local Threat Desktop App Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** A small Windows app that sends a copied Local list, with the right capsuleer and system, to eve-threat-server.

**Architecture:** `LocalThreat.Core` (net10.0, no Windows calls) holds every decision and is unit tested. `LocalThreat.App` (net10.0-windows, WPF) supplies windows, clipboard, hotkey, tray and the UI. The server only gains a copy button.

**Tech Stack:** C# / .NET 10, WPF, WinForms `NotifyIcon`, DPAPI, xUnit, GitHub Actions.

**Spec:** `docs/superpowers/specs/2026-12-12-desktop-tray-app-design.md`

## Global Constraints

- New repo `Coop25/eve-threat-tray` (public, branch `master`), local `F:\GitHub\eve-threat-tray`.
- Say "capsuleer", never "pilot". Colors from the server's `:root` tokens. Window 400 px wide.
- Never log or store clipboard text; never log the token.
- No NuGet runtime dependencies.
- Limits: 5,000 lines, 256 KiB (UTF-8). Name rule `^[A-Za-z0-9][A-Za-z0-9 '\-.]{1,35}$`.
- `client` is `eve-threat-tray/<version>`; first release v0.1.0.

## Review Focus

- Clipboard locked by another program: retry briefly, never crash (Task 4).
- Clipboard marked private by a password manager (`ExcludeClipboardContentFromMonitorProcessing`): never sent (Task 4).
- Unreadable or corrupt `config.json`, or a token encrypted on another PC: start as not connected (Task 3).
- Log file growing by megabytes, or ending mid-line: read only the new part, never a half line (Task 2).
- Endpoint answering with HTML or a redirect (proxy, wrong URL): shown as a failure, token not forwarded (Task 3).

---

### Task 1: Repo and Local list detection

**Files:** `LocalThreat.slnx`, `Directory.Build.props` (version), `src/LocalThreat.Core/LocalList.cs`, `tests/LocalThreat.Core.Tests/LocalListTests.cs`

**Produces:** `LocalList.Parse(string text) -> IReadOnlyList<string>?` (null: not a list of names); `LocalList.Pick(IReadOnlyList<string> names, IReadOnlyList<string> loggedInRecentFirst) -> string?`

- [ ] Tests: CRLF/LF/CR split; trims space, tab, NBSP; blank lines ignored; null for a URL, a password with symbols, one bad line, empty text, `local-threat:` text, 5,001 lines, over 256 KiB; `Pick` ignores case and prefers the most recently used client.
- [ ] Implement, `dotnet test` passes, commit.

### Task 2: Chat logs

**Files:** `src/LocalThreat.Core/ChatLogs.cs`, `tests/.../ChatLogsTests.cs`

**Produces:** `record SystemChange(string System, DateTime Utc)`; `ChatLogs(string folder)` with `SystemChange? Current(string character, DateTime clientStartUtc)`

- [ ] Tests, with real-format UTF-16 files: U+FEFF on every line; last change wins; spoofed player line ignored; newest file per listener by file name; a file named before `clientStartUtc` gives null; appended lines are picked up; a half-written last line is ignored until complete; missing folder gives null; works while a writer holds the file open.
- [ ] Implement with per-file offsets, test, commit.

### Task 3: Connection, config, sending

**Files:** `Connection.cs`, `AppConfig.cs`, `ScanSender.cs`, `SendQueue.cs` in Core, and their tests

**Produces:**
- `Connection.TryParse(string, out Connection)` with `Uri Endpoint`, `string Token`
- `ConfigStore(string dir, ISecretProtector)` with `Load()`, `Save(AppConfig)`
- `ScanSender.SendAsync(Connection, ScanRequest, CancellationToken) -> SendResult(SendStatus Status, string Message, Uri? Url, TimeSpan RetryAfter)`; `SendStatus { Delivered, NoPageOpen, Unauthorized, Forbidden, Rejected, Busy, Unreachable }`
- `SendQueue.Enqueue(ScanRequest)`, event `Finished(ScanRequest, SendResult)`

- [ ] Tests: http refused except localhost; each row of the spec's response table; `url` on another origin dropped; redirect and HTML are failures; one in flight, newest waiting wins; a second 429 is final; a corrupt config or undecryptable token loads as not connected; the token is not in the file as plain text.
- [ ] Implement, test, commit.

### Task 4: Coordinator

**Files:** `src/LocalThreat.Core/Coordinator.cs`, tests

**Consumes:** everything above. **Produces:** `Coordinator` with `OnCopy(string)`, `OnHotkey(string)`, `Recent`, `Paused`, events `Changed`, `Notify(string)`, `OpenPage(Uri)`; interface `IEveClients.Snapshot() -> IReadOnlyList<EveClient(string Name, DateTime StartedUtc)>`, most recently in front first

- [ ] Tests: auto send needs 2 names and a logged-in capsuleer; right system with two clients in different systems; no system field when unknown; same text, capsuleer and system within 30 s sent once, but resent after a failure; hotkey allows one name; a late log line stamped at or before the copy resends once, a later stamp does not; 401/403 pause both paths; page opens once, then not until `Delivered` or 10 minutes; one notification per outage.
- [ ] Implement with `TimeProvider`, test, commit.

### Task 5: Windows app

**Files:** `src/LocalThreat.App/` (`App.xaml.cs`, `MainWindow.xaml(.cs)`, `Theme.xaml`, `EveWindows.cs`, `MessageWindow.cs`, `Tray.cs`, `Startup.cs`, fonts, icon)

- [ ] Window per the spec and mockup: first start, Home, Settings.
- [ ] Clipboard listener, hotkey capture and registration, tray, single instance, start with Windows, DPAPI.
- [ ] Run it against a fake `exefile.exe` window, a fake log folder and a local fake server; screenshot every screen and compare with the mockup; commit.

### Task 6: Server button

**Files:** `static/profile.html`, `static/profile.js`, `scripts/profile.test.cjs`, `README.md`

**Produces:** `desktopConnectionString(endpoint, token) -> "local-threat:v1:<endpoint>#<token>"`

- [ ] Test the string, add **Copy for desktop app** to the new-token panel, update the steps and README, run the node tests and type check, PR.

### Task 7: Release

- [ ] CI and release workflows, README, font license.
- [ ] Fresh review of the whole app; fix findings.
- [ ] Live check with the owner's EVE client, then tag v0.1.0 and the server release.
