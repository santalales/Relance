# Features: what Relance does

Loaded from CLAUDE.md. What each part of the app does. How it looks is in `ui.md`; how it works underneath is in `functional.md`.

## Routine
- The routine is split by kind (gym, mobility — physio counts as mobility —, stretch, foam), each with a times-a-week goal (`routine_kinds`). Each kind has workouts (sessions) of exercises, typed or picked from the library, done N times a week or on days. The editor is three pages: overview (goal per kind) → kind (workouts + counts) → workout (exercises).
- Each workout has a `mode`: `tick` (tapped done, a workout row without sets) or `sets` (weight and reps), chosen when it is created; defaults are sets for gym, tick for the rest. Gym and physio are separate, even on gym days.
- No starting routine: a fresh database has only the exercise library. The sample routine and history live in the tests (`fixture_test.go`).
- Exercises are grouped by one main muscle only (no secondary muscles).
- Unsaved routine changes (the draft) can be discarded from the Routine page, and are dropped an hour after their last edit.

## Today (the day page)
- Today is the day page (`/?date=`, ‹ › and swipe). Any day can be logged or changed: past, today and later days alike.
- It shows only that day: what is left first ("To do"; "Not done" on a past day), then what was done ("Done").
- A day-planned workout missed earlier this week counts as to do; never a later day's workout.
- No separate "exercise lists" panel.
- "Log a workout" opens `/extra`: first a form for a new workout, then a dropdown of the routine's workouts not yet done that day (filed under the routine in force that day, never scheduled, edited in the editor or copied to a draft).

## Tap-when-done workouts
- A tap on the card's Log button marks done as planned (no `workout_items` rows); it turns into a green Done.
- "Change" in the opened card opens `/list/{id}?date=`: that day's exercises with an amount each, ✕ to remove, a dropdown to add; Save marks it done with exactly that list (`workout_items`).
- Unticking asks first ("Mark … as not done?") and deletes the workout and its items.

## Logging sets
- A new log starts from last time's sets.
- In the log form exercises can be removed or added (from the library of the workout's kind) and sets added (Add Set, under the sets) or the last one removed (a ✕ on the last row only, like the exercise ✕), for that workout only. The routine never changes from there.

## Week
- One week only, starting Sunday or Monday (the `week_start` setting).
- A day only opens the day page: nothing is ticked from the week.
- Rides and runs show their type (`humanType`), in the day line and the week totals.

## Rides and runs
- More detail on `/activity/{id}`, from the synced `activities` columns; a complement to intervals.icu, not a copy.

## Progress
- For the exercise picked from a list: estimated 1RM (Epley, sets of 1–10 reps only) and volume (the best single set of the session by kg × reps; most reps in a set for bodyweight). Keep the formulas grounded in the literature cited in README.
- One chart with both lines, each shown or hidden by its chip; which are shown is saved per user. No list of past sessions and no line explaining the calculations. Under the chart, one session's full data: the latest, or the day of a tapped point.
- The list is managed in Settings (chips to remove, search + category filter to add); defaults are Bench Press, Deadlift, Back Squat, Overhead Press, Pull-up.
