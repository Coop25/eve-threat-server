# Map: System Locator and a Visible Near Bubble — Design

## Intent

The Near box looked broken: setting it only drew a few-pixel ring and changed
which kills pop up, with no other feedback. Capsuleers also had no way to find
a system except zooming around. Add a way to jump to any system, and make Near
visibly do something.

## Goals

- **Find system** box on the map (top centre, over the canvas): suggestions
  from the map's own systems as you type (known space and wormholes); picking
  one flies the map there zoomed to name level, pulses the system for ~2.5 s,
  and opens its side panel. Esc clears the box.
- **Near bubble:** with a Near system set, every system within N jumps gets a
  soft cyan tint.
- **Locate button** beside the Near box: flies to the Near system with the
  same pulse.

## Non-goals

- Changing what Near does to popups.
- Route planning or jump counts between two arbitrary systems.

## Approaches

Picked: a separate Find box plus a more visible Near (approved). Rejected:
making Near itself fly the map on every change (mixes "where am I" with "show
me this"); server-side search via `/api/systems` for Find (the page already
holds every map system's name, so suggestions are instant and include
wormholes).

## Rules (builder's calls)

- Suggestions: names starting with the text first, then names containing it,
  each alphabetical, at most 10; case-insensitive.
- Finding a wormhole system while Wormholes is off turns Wormholes on (the
  capsuleer asked to see it).
- An unknown name shows "No system called X on the map." and leaves the view.
