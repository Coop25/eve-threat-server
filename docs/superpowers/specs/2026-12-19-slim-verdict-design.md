# Slim verdict banner

Date: 2026-12-19. Status: approved in conversation.

## Intent

On an iPad kiosk the verdict banner and the count strip take the height of about
five capsuleer rows. A slim mode folds them into one line so more of the list
fits, while still saying DANGER, why, and who.

## Design

- One line in the verdict's color: level, headline without its "Danger:" prefix,
  driving capsuleers worst first (as many as fit, then "+N more"), the counts as
  text with zeros left out, and an arrow that switches between slim and full.
- Tapping a name in slim mode opens the kill breakdown (the user's choice: a
  zKillboard link would leave the kiosk). The full banner keeps its zKill links.
- Works for every verdict, in and out of kiosk mode.
- Remembered per browser. Until it is changed, kiosk starts slim and
  everything else starts full. A new danger scan never expands it.
- Coverage, label and "Not found, not safe" notes stay visible in slim mode.
- The full banner is unchanged apart from the arrow. No API or scoring changes.

## Approaches

1. **A slim variant in the existing renderer** (picked): one opts flag, and the
   chips can become breakdown buttons.
2. CSS only: hides the reasons, but cannot change what a name does.
3. Fold on scroll: the kiosk is rarely touched, so it would stay big.
