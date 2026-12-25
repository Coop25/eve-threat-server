# Desktop scan API

Send a copied Local member list to eve-threat-server from your own program:
a desktop tool, a script, an overlay. The scan lands in your current session
(personal or channel) exactly like a paste on the scan page, and any open scan
page updates live.

## 1. Get the address and a token

On the server's **Profile** page:

- **Desktop app endpoint**: the full URL to post to, for example
  `https://threat.example.com/api/v1/scans`. Use it as shown; don't build it
  yourself.
- **Tokens**: create one per PC or program. If the form asks what the token
  can do, leave **Send scans** ticked: this API needs it. The token is shown
  **once**: store it like a password (for example in the OS credential store).
  Revoke it on the same page; an admin can also revoke it.

A token acts as you: anything it sends goes to your current session and your
corp mates in a channel see it.

## 2. Send a scan

```http
POST /api/v1/scans
Authorization: Bearer <token>
Content-Type: application/json

{
  "text": "Vexa Morrow\nAshen Kirov\nKorrin Thale",
  "system": "Tama",
  "character": "Korrin Thale",
  "client": "my-tool/1.0.0"
}
```

| Field | Required | Meaning |
|---|---|---|
| `text` | yes | The clipboard text as copied from Local (one name per line). Send it raw; the server parses it. |
| `system` | no | The solar system: a name (any case, e.g. `"tama"`) or an ID (`30002813`, as a number or string). Omit or send `""` / `null` when unknown. |
| `character` | no | Which of your characters copied it; shown as "scanned by" on the page. Trimmed, at most 64 characters. |
| `client` | no | Your program's name and version, e.g. `"my-tool/1.0.0"`. Only logged on the server (first 64 characters). |

How `text` is read:

- Split on line breaks (`\n`, `\r\n` or `\r`); spaces, tabs and non-breaking
  spaces are trimmed from each line.
- A line counts as a name when it matches EVE's name rules:
  `^[A-Za-z0-9][A-Za-z0-9 '\-.]{1,35}$`. Other lines are skipped silently.
- Duplicates are dropped (ignoring case, first spelling kept).
- Limits: by default at most **5,000 lines** and **256 KiB** (the server owner
  can change them with `ETS_SCAN_MAX_LINES` / `ETS_SCAN_MAX_BYTES`). The request
  body itself may be up to twice the byte limit to leave room for JSON escaping.

Tip: EVE writes your character's current system to its chat logs
(`Documents\EVE\logs\Chatlogs\Local_*.txt`, UTF-16, when "Log chat to file" is
on): the last line like
`[ 2026.12.12 21:10:31 ] EVE System > Channel changed to Local : Tama` names
it, and the file header's `Listener:` line names the character.

## 3. Read the answer

Every response is JSON. Errors are `{"error": "<message>"}`.

| Status | Body | What to do |
|---|---|---|
| `200` | `{"delivered": true, "url": "...", "session": "...", "system_resolved": true}` | Done. A scan page for that session is open and was updated, so don't open a browser. |
| `200` | `{"delivered": false, ...}` | Done, but no scan page is open: open `url` in the user's browser if that suits your program. |
| `200` | `... "system_resolved": false` | The scan was kept, but the `system` you sent was not recognised; the page shows it as an unknown system. |
| `401` | `missing or invalid token` (with `WWW-Authenticate: Bearer`) | Token missing, wrong or revoked. Stop sending and ask the user for a new token. |
| `403` | `this account no longer has access` | The user's access was removed. Stop sending. |
| `403` | `this token cannot send scans` | The token was made without Send scans. Stop sending and ask the user for a new token with it ticked. |
| `413` | `scan too large: at most 5000 lines and 256 KiB` (the server's limits) | Don't resend the same text. |
| `422` | `no character names found`, `invalid JSON body` or `unreadable request body` | Nothing that looks like a Local list (or bad JSON). Don't resend the same text. |
| `429` | `too many scans; slow down` (with `Retry-After: <seconds>`) | Wait `Retry-After` seconds before the next request. |
| `503` | `token check unavailable` (with `Retry-After: 5`) | The server could not check the token right now. Wait `Retry-After` seconds, then try again. |
| `500` | `failed to submit scan` | Server error. Try again later. |

`url` is the scan page (`https://threat.example.com/`); `session` is the
session ID the scan went to.

## Limits and good behaviour

- **Rate limit:** per token, a burst of 5 scans, refilling at 1 per second.
  Over it you get `429` with `Retry-After`.
- Send a scan when the user copies Local (or presses your hotkey), not on a
  timer. Skip sending the same text again within a few seconds.
- Keep at most one request in flight; if the user copies again meanwhile, send
  only the newest.
- Use HTTPS (the public address normally is) and never log the token or the
  clipboard text.

## Examples

curl:

```sh
curl -sS https://threat.example.com/api/v1/scans \
  -H "Authorization: Bearer $ETS_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"text":"Vexa Morrow\nAshen Kirov","system":"Tama","client":"curl"}'
```

PowerShell (sends the current clipboard):

```powershell
$body = @{ text = (Get-Clipboard -Raw); client = "powershell" } | ConvertTo-Json
Invoke-RestMethod -Method Post -Uri "https://threat.example.com/api/v1/scans" `
  -Headers @{ Authorization = "Bearer $env:ETS_TOKEN" } `
  -ContentType "application/json" -Body $body
```

Python:

```python
import os, requests
r = requests.post(
    "https://threat.example.com/api/v1/scans",
    headers={"Authorization": f"Bearer {os.environ['ETS_TOKEN']}"},
    json={"text": open("local.txt", encoding="utf-8").read(), "system": "Tama", "client": "py/1.0"},
    timeout=10,
)
if r.status_code == 429:
    print("slow down for", r.headers.get("Retry-After"), "s")
elif r.ok and not r.json()["delivered"]:
    print("open", r.json()["url"])
else:
    print(r.status_code, r.json())
```
