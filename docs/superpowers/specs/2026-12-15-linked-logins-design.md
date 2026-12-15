# Linked logins (Discord + EVE on one account)

## Intent
A person who signs in with Discord and with one or more EVE characters should
land in one account: the same permissions, settings, personal blue/watch list,
intel session, channel and desktop tokens, whichever login they use. People
link their own logins from the profile page; signing in to the other provider
is the proof of ownership. This reverses the EVE SSO spec's "no linking, no
alts" non-goal.

## Goals
- A "Linked logins" section on the profile page: the account's own login plus
  every linked login, "Link Discord" and "Link EVE character" buttons, and
  "Unlink" on each linked row.
- Linking a login that already has its own account here **merges** that account
  into the signed-in one (the user asked for existing accounts to link too).
- After linking, signing in with any of the account's logins opens the account.
- Admins see each account's linked logins on the users page and can unlink one.

## Non-goals
- No change to which ID an account is keyed by; no re-keying when unlinking.
- No undo of a merge (the absorbed account's data stays merged).
- No cap on the number of Discord or EVE logins per account.

## Anti-goals
- Linking must never let a person who has no access get access on their own:
  only an account with access can link, and a login an admin removed
  (re-add required) cannot be linked.
- A cross-site page must not be able to start a link (it would silently merge a
  victim's own accounts).
- Breaking existing sessions, Discord or EVE redirect URLs, or admin flows.

## Approaches
1. **A login → account mapping table (chosen).** `user_logins(login_id PK,
   user_id FK app_users ON DELETE CASCADE, username, avatar_url, linked_at,
   last_used_at)`. The account ID stays the key of everything else, so
   settings, standings, sessions and tokens need no changes outside the merge.
2. Re-key all data to a new synthetic account ID. Touches every table and every
   existing cookie; no benefit over 1.
3. Copy data between two accounts on every change (keep them in sync). Fragile
   and doubles every write.

## Decisions
- **Primary login:** an account's own `user_id` is its primary login. It is not
  stored in `user_logins` and cannot be unlinked. Linked logins can be.
- **Sign-in:** a login ID found in `user_logins` signs in as its account. The
  account's name and picture stay the primary login's; the linked row's name,
  picture and last-used time are refreshed. Otherwise sign-in works as today.
- **Session:** the session cookie gains `login` (the login actually used). Old
  cookies without it are treated as login = subject. On every request, a
  session whose login is not the subject must still be linked to it, so an
  unlink takes effect at once.
- **Super-admins:** an account is a super-admin if its ID or any of its linked
  login IDs is in `ETS_SUPER_ADMIN_USER_IDS`.
- **Starting a link:** `POST /auth/link/discord` and `POST /auth/link/eve`
  (POST so CrossOriginProtection refuses cross-site starts; rate limited).
  Requires a session with access. Sets a signed `ets_link` cookie holding the
  account ID (10 min), then the normal OAuth redirect. The existing callbacks
  handle the return, so no new redirect URL needs registering.
- **Finishing a link (callback with a valid `ets_link` matching the current
  session's account):**
  - login is the account itself or already linked to it: nothing to do;
  - login is in `app_user_readd_required`: refused ("removed by an admin");
  - login has no account: add the mapping, drop its access request;
  - login belongs to another account B (as B's primary or a linked login):
    merge B into the current account A in one transaction, and B's ID becomes
    a linked login of A.
  The user lands back on `/profile` with a `?linked=` or `?link_error=` notice.
- **Merge B into A:**
  - permissions: A gets the OR of both;
  - settings: A's kept if A has any, otherwise B's moved;
  - personal standings: B's moved where A has no entry for the same entity,
    the rest dropped;
  - desktop tokens: moved to A (the desktop app keeps working);
  - B's linked logins: moved to A;
  - B's personal session: its scans moved into A's personal session;
  - B's open channel: given to A if A has none open, otherwise ended;
    B's ended channels re-owned to A;
  - B's channel membership: moved to A if A is in none, otherwise dropped;
  - B's row is deleted (its old cookies stop validating), along with any
    access request or re-add marker for B.
  Afterwards the live hub closes B's streams and refreshes A's session/lists.
- **Unlink:** `DELETE /api/me/logins/{id}` (own linked logins) and
  `DELETE /api/admin/users/{id}/logins/{login}` (admins). The login becomes a
  fresh identity with no access; its sessions stop at the next request.
- **Admin add:** adding an ID that is a linked login is refused (409, names the
  account).
- **Removal:** removing an account deletes its links (FK cascade).
- **API:** `GET /api/me` and `GET /api/admin/users` include each account's
  logins: `{id, provider, username, avatar_url, primary, current}`.

## Left to the builder
- Exact profile-page styling, in line with the existing profile cards.
- Wording of notices.
