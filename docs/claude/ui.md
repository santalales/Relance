# UI: how Relance looks and is laid out

Loaded from CLAUDE.md. Rules for appearance, layout and interaction. What each screen does is in `features.md`; how it works underneath is in `functional.md`.

## Principles
- Fast and minimal. No extra panels, summaries or numbers nobody asked for. iPhone home-screen web app first.
- Phone and computer work the same way: no long press or right-click.
- Spacing comes from one scale in app.css (`--gap` between blocks, `--gap-in` inside a block, `--gap-s` between small items, `--pad` inside cards and at the page edge), with one set of values for phones and one for computers (≥900px). Use these, never a one-off margin or gap.
- No `<details>` disclosure triangles: our own `.fold` cards instead.

## Layout
- Layout follows the screen: phone portrait is one column with tabs at the bottom; desktop (≥900px) has tabs on top; a phone sideways has tabs down the left side. Respect safe-area insets.
- Phone: buttons span the full width, stacked (thumb reach, as iOS apps do).
- Wide layouts (desktop and phone sideways) use two columns (`.cols`, log form, Progress) only when both columns have something in them; a single column is centred (about 560px wide), never glued to the left half. Week shows seven days across.
- On wide screens, a button in a centred block is sized to its label (with a minimum width), not stretched across the column.

## Buttons and empty states
- One filled (`.primary`, blue) button per screen: the most likely action. Other actions are plain (`.btn`, outlined) or tonal (`.tonal`, light blue tint with blue label). Differentiate by style, not size (Apple HIG, Buttons).
- Empty states are a small centred block: one short line, then its action(s) (NN/g, empty states). On Today with no routine: "No routine yet.", "Create your routine" (filled), "Log a workout" (plain).
- Day page: "Log a workout" is the filled button at the end of the to-do column, except in the no-routine empty state above.
- Every workout card ends in the same 64px button, so the open/close chevrons line up down the page: tonal "Log" while to do, green "Done" once done. One design for both kinds: on a gym (sets) card Log opens the log form and Done opens what was logged; on a tap-when-done card Log marks it done at once and Done asks before unmarking.

## Screens
- Day page: each workout is its own card, closed by default (name, status, and its Log or Done button); tapping it opens its exercises and actions. On wide screens "To do" / "Not done" is the left column and "Done" the right.
- Week tab: one week only, in the app's own style: never a month, and not a copy of intervals.icu's calendar.
- Routine editor: three pages (overview → kind → workout). Keep it that way: no long single page.
- Progress chart: one chart, never two y-axes. Chips above it show or hide each line (both on by default). With both lines on, each is indexed to its first session (% change) with its real latest value labelled at its end; one line alone uses its own unit. Colours are picked in Settings from `chartColors` (validated palette), never the same for both. Identity never by colour alone: 1RM solid with round dots, volume dashed with square dots. Hovering a point shows only its date and that line's real value (e.g. "Tue 1 Dec · e1RM: 117 kg"). Under the chart, a card shows one session's full data (e1RM, volume, every set): the latest by default, the tapped point's day after a tap.
- Durations show as hh:mm:ss (`hms`).

## Brand
- The app is Relance. The brand is written by Roy in Claude Chat: `docs/brand-identity.md` (what Relance is, the name, what it communicates, personality, colour, typography) and `docs/logo-brief.md` (the symbol, its influences, colour, uses, deliverables). UI work follows them.
- These docs hold Roy's text exactly: when he sends a new version, replace the file with it word for word, adding and leaving out nothing.
- You may suggest adding meaning to them, or point out where a code change makes them wrong (accent colours, fonts, icons, name), but only as a proposal: show Roy the exact text first. Commit it only once he approves, and only on the `brand-identity` branch.
- Logo files: `docs/relance-symbol.svg` (the symbol) and `docs/relance-lockup*.svg` (symbol + RELANCE wordmark in Manrope SemiBold, outlined: on navy, navy, white, stacked). In the app they are `templates/brand.html` (drawn in `--brand`: navy on light, white on dark): the stacked lockup centred above the sign-in/sign-up form; the horizontal lockup at the left of the desktop top bar, lined up with the content column; the symbol alone at the top of the side rail. Phone portrait shows no logo (the home-screen icon is the brand). Icons: `static/icon-*.png`, `icon-maskable-512.png`, `favicon.svg` / `favicon-32.png` (heavier strokes so 16 px stays legible).
- In the app: a clear blue accent (#1F6FEB light, #4C8DFF dark) on neutral greys; the system font.

## Assets
- Bump `assetVersion` in handlers.go (and the list and cache name in static/sw.js, and the manifest icon URLs) when CSS/JS/icons change.
