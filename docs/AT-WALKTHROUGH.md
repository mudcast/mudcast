# Assistive technology walkthrough

A script for a person who uses a screen reader, magnifier, forced colors or keyboard alone.
**Status: not yet carried out by anyone, and no screen-reader user has validated the player.**
Automated tests check which text reaches the live regions. They cannot check what is actually
spoken, whether it is interrupted, or whether it is pleasant to use. Human results are tracked
separately from automated results, and feedback alone is not sign-off.

There are two ways to run this walkthrough:

- **Hosted demo (preferred for nontechnical volunteers).** Open <https://mudcast.org/?demo=1> on a
  phone or computer, in the browser and screen reader you already use. No installation, download,
  or MUDcast account is needed, and there is nothing to build or run. The short [five-minute feedback guide](SCREEN-READER-FEEDBACK.md)
  is enough for most volunteers; the hosted steps below add a few more checks.
- **Local developer fallback.** The full deterministic walkthrough in Parts 1 to 4 below, on your
  own computer with invented data and test buttons. This needs a MUDcast copy and Node 22, and
  still uses no account, stream, or network. It is preserved unchanged for developers and for
  checking events the hosted demo does not contain (AI decisions, masking, blackout, bursts, drops,
  replay timing, pairing pages).

The hosted demo is offered to volunteers only after the other opening gates pass and the operator
records that invitation under the hosted accessibility gate. If `/?demo=1` does not load, is
not clearly labelled as a synthetic demo, or asks you to sign in or install something, record
that as the result and stop. Do not install anything to work around it.

If a step does not work, write down what you heard and move on. An unexpected result is useful.

## Hosted demo: `/?demo=1`

Use your normal speech rate and verbosity. Note them in your results if you are willing.

The demo is a clearly labelled synthetic broadcast through the real player. It is a fixed script:
no person or AI is playing. One run lasts 74 seconds and then stops; it does not repeat by itself.

**The start button** is just after the player. It is named **Restart demo** while the script is
playing, **Replay demo** once it has ended, and **Start demo** when it is waiting for you, for
example because your device asks for reduced motion. Whatever its name, it plays from the
beginning, and you can press it as often as you like. Set the speech mode first: the first room
change comes about a second after you press it.

What happens in one run:

| Seconds from the start | Event |
|---|---|
| 1 | Moves to The Old Bridge |
| 3 to 9 | Fights a marsh troll. Hit points fall from 120 to 64 |
| 19 | Moves to Ferry Landing |
| 34 | Moves to The Drowned Chapel |
| 37 to 55 | Fights a bone sentinel. This longer fight is the easier one to catch for H4 |
| 63 | Moves back to Ferry Landing |
| 74 | The demo ends. The text stays on the page |

For each hosted step, record **pass**, **fail** or **unsure**, and the words you heard if they
differ. The player's buttons (**Pause**, **Screen-reader speech mode**, **Keys**) are the
supported path, and the only one you need on a phone. On a computer, `Alt` shortcuts are an
alternative to try only if you want to, and any clash with your screen reader, browser, or menus
is itself a finding.

| # | Do this | Expected |
|---|---|---|
| H1 | Open <https://mudcast.org/?demo=1> (`/?demo=1`) | The main heading is "Synthetic demo", and the player's status is "Demo", never "Live". It is playing, or waiting at **Start demo**. There is no sign-in prompt and nothing to install. If a sign-in or download is demanded, stop and report the exact wording |
| H2 | Set **Screen-reader speech mode** (labelled "Speech" on screen) to **Rooms & Highlights**. Press the start button and listen to the end | "Speech mode: rooms and highlights". Then each new room's name once; "Fighting a marsh troll." and "Combat over." once each, and the same for a bone sentinel; then "Demo ended." Other game text is not read out. Is the first room name cut off? |
| H3 | Press the start button. Press **Keys**, then **Speak Room**, then **Close shortcuts dialog** | Room, zone and exits, such as "The Old Bridge, in Fenwick. Exits: e, w.", spoken inside the dialog and not repeated on closing. Are the one-letter exits clear? |
| H4 | Press the start button. Press **Keys**, then **Speak Vitals**. Leave the dialog open, press it again during a fight, then close the dialog | "Hit points", "Mana" and "Move", each with its number and maximum. During a fight the opponent and its condition follow, such as "Fighting a bone sentinel, has some cracks." Outside a fight no opponent is named |
| H5 | Optional: press **Keys**, then **Speak AI** | "No AI decision trace available." This demo has no AI, so hearing that is a pass. Is the wording clear? |
| H6 | Set speech to **All lines**. Press the start button and listen to the end | Whole lines in order, then "Demo ended." Does speech fall behind, repeat itself, cut itself off, or say how many lines were skipped when output outruns it? |
| H7 | Press the start button. Press **Pause** (or `Alt+P`). Wait about 20 seconds, then press the same button, now named **Catch up** (or `Alt+C`) | "Demo paused", no game speech while paused, then "Resumed demo." with a count of new lines. Missed lines are in the transcript but not read out on catch-up. If the demo ends while you are paused, "Demo ended." is spoken and **Catch up** still works |
| H8 | Set speech to **Off**. Find **Demo MUD terminal output** and browse a few lines yourself, during the demo or after it ends | Lines read in order at your own pace: a room name, exits, fight lines, and a prompt such as "64H 42M 87V" (health, mana, movement). Blank lines are not noisy, and text can be selected and copied |
| H9 | Optional: with speech **Off**, press the start button and listen to the end; then reload the page | Only a short start message, such as "Demo ready.", and "Demo ended." are spoken. Reloading plays the demo from the beginning, or waits at **Start demo**, without sign-in. Your speech mode is remembered. Note anything offered twice |
| H10 | Optional: move through the whole player with Tab, or by swiping on a phone. Open **Aa** (reading settings) and change the font size | Every control has a name, focus is always visible, nothing traps you, and each font-size change is spoken with focus staying on the control. On a phone, controls are easy to hit. Note any `Alt` shortcut that clashes with your setup |
| H11 | Optional, if you use magnification, large text or a contrast theme: turn on your usual settings and watch one run | Game text, numbers, controls and focus are readable, and the page does not scroll sideways. Note anything hidden, cut off or hard to see |

Hosted volunteers do not need to test AI decisions, masking, blackout, connection drops, bursts,
replay controls, pairing, clip saving, or sign-in. Those stay in the local fallback below, where test
buttons can produce them on demand. Leave clips alone on the hosted demo unless the person who
invited you specifically asks otherwise.

Only have five minutes? Do H2, H3, H7 and H8, or follow the shorter
[screen-reader feedback guide](SCREEN-READER-FEEDBACK.md).

## Local developer fallback

Everything in Parts 1 to 4 runs on your own computer with invented data. No account, stream or
network is used.

### Set up

1. Run `make web`, then `node tests/at/server.mjs`. It needs Node 22.
2. Part 1 is at <http://127.0.0.1:8099/at/>. Part 2 is at <http://127.0.0.1:8099/>. Part 3 is at <http://127.0.0.1:8099/pair>.
3. Use your normal speech rate and verbosity. Note them on the results form.
4. If a step does not work, write down what you heard and move on. An unexpected result is useful.

One pass takes several sittings if you test more than one screen reader. The replay and speech steps matter most:
if time is short, do 1 to 14.

| Combination | Priority |
|---|---|
| NVDA with Firefox, and with Chrome | first |
| JAWS with Chrome | first |
| VoiceOver with Safari on macOS | first |
| Orca with Firefox | second |
| VoiceOver on iOS, TalkBack on Android | second |
| Windows contrast theme, no screen reader | second |

This table is also a recruitment checklist for the operator: it shows which combinations have
not yet been heard from. A hosted volunteer only needs to record the combination they actually
used; nobody needs to install a different screen reader for this test.

## Part 1: the player

The test page has a "Test controls" section, then the player. Interruptions wait 5 seconds, so you can move first.
For each step, record **pass**, **fail** or **unsure**, and the words you heard if they differ.

### Speech

| # | Do this | Expected |
|---|---|---|
| 1 | Start live stream | "Connecting", then "Connected". Is either cut off? |
| 2 | Speech: Rooms & Highlights. Change room, then Marker | Room name once, marker once, no transcript lines |
| 3 | Fight a goblin, Switch to an orc, End the fight | "Fighting a goblin", "Fighting an orc", "Combat over", once each |
| 4 | Fight a goblin, then `Alt+V` | Hit points, mana, move, then the opponent and its condition |
| 5 | `Alt+R`, then AI decision and `Alt+A` | Room, zone and exits; then the decision |
| 6 | Speech: All lines. Start steady output for a minute | Whole lines, in order. Does speech fall behind or cut itself off? |
| 7 | Send 200 lines at once | A short batch, and how many lines were skipped. Can you still use the page? |
| 8 | With steady output on, `Alt+P`, wait, then `Alt+C` | "Live feed paused", silence, then "Resumed live feed" with a count. The missed lines are in the transcript but not read |
| 9 | Open Keys, press Speak Vitals, close it | The reply is spoken inside the dialog, and not repeated on closing |
| 10 | Black out for 10 seconds, with focus in the transcript | Blackout is announced, focus stays usable, and the lift is announced. `Alt+V` in between says it is blacked out |
| 11 | Hide location for 10 seconds, then `Alt+R` during it | Says the location is masked, never the room name |
| 12 | Drop the connection; later, End the stream | Lost and restored are announced; then "Stream ended" |

### Replay

| # | Do this | Expected |
|---|---|---|
| 13 | Speech: All lines. Load 5-second replay | Five lines, then "Replay ended." once. **Is the last line cut off?** Repeat with Speech off |
| 14 | Load 90-second replay. Tab to Play, press it twice | "Replay playing from the start", then "Replay paused". Is the button's new name read too, and is that too much? |
| 15 | Tab to the timeline. Arrow keys | A time such as "5 seconds of 1 minute 30 seconds" on each press, moving 5 seconds |
| 16 | Play, and leave focus on the timeline for 30 seconds | At most one time update every 10 seconds or so. **Does your screen reader read every movement instead?** |
| 17 | Page Up, Page Down, Home, End on the timeline | Moves by larger steps, and to the start and end, with the time spoken |
| 18 | From the transcript, press Escape | Focus goes to Play or Pause. In browse mode this may take two presses |
| 19 | Reset, then change the speed | "Replay reset to the start"; the chosen speed is reported as pressed |

### Keyboard, reading and vision

| # | Do this | Expected |
|---|---|---|
| 20 | Tab through the whole player and back | Every control has a name, focus is always visible, nothing traps you |
| 21 | In the test page's text field, press `Alt+P` and `Alt+V` | The player does nothing. On a Mac, Option types its character |
| 22 | Do any `Alt` shortcuts clash with your screen reader, browser or menus? | List them. None is known to be safe everywhere |
| 23 | Browse the transcript line by line; select and copy text across a marker | Lines read in order, blank lines are not noisy, the marker is copied |
| 24 | Reading settings: raise the font size to its limit | Each size is spoken, "largest" at the end, and focus stays on the button |
| 25 | High contrast theme, at 200% and 400% zoom | All text and controls readable, no sideways scrolling outside the transcript |
| 26 | Windows contrast theme | Meters, both timelines, pressed buttons and focus are visible |
| 27 | On a phone: swipe through the player, and drag the timeline | Controls are easy to hit, and the timeline can be adjusted with the screen reader's own gesture |
| 28 | Save Clip on the live stream: Cancel, then again and Save | The dialog is read, focus returns, the result is spoken once and its link stays reachable. Nothing is published here |

## Part 2: the app

| # | Do this | Expected |
|---|---|---|
| 29 | Open Clips, MUDs, Dev Kit and Watch in turn | The page title changes each time. Do you hear that the view changed? |
| 30 | List headings on each view | One top-level heading, and no skipped level |
| 31 | Play Clip | Focus moves to the player stage. Is "Clip loaded" heard over the first lines? |
| 32 | Refresh, on Watch, Clips and MUDs | Focus stays on the button and the result is spoken |
| 33 | Open Go live, then Tab past its last choice | The menu closes and focus lands on something visible |
| 34 | On Watch, press Review clip, Tab to Save Clip, press it twice quickly | Focus stays on the button, and one result is spoken, once. Is "Saving…" read, and is that useful? Nothing is published here |
| 35 | Tab on from Save Clip | Download, then the "Open public clip" link. The link leads nowhere in this test |

## Part 3: pairing

Open <http://127.0.0.1:8099/pair>. The codes are invented; the two digits are seconds. Nothing is approved for real.

| # | Do this | Expected |
|---|---|---|
| 36 | Enter `WAIT30`, Tab to Continue, press it, then wait | "Too many pairing attempts" with the time, once; silence; then "You can try pairing again now." Focus is in the code field |
| 37 | During that wait, read the page line by line | The visible time counts down. You also meet a hidden copy with the starting time. **Is that confusing?** |
| 38 | Enter `LEFT45`, then wait on the details | Reading "Code expires in" gives the current time. A warning is spoken once at 30 seconds, and once when the code expires |
| 39 | Enter `SLOW15`, type a name, tick the box, press Approve | Focus goes to "Check the broadcast details". The wait is spoken once, then its end once |

## Part 4: docs

These need a staged site (`make site`).

| # | Do this | Expected |
|---|---|---|
| 40 | In the docs, search for "tintin", pausing after typing | The number of results is spoken once, about half a second after you stop |
| 41 | Docs in High Contrast, on a system set to light | Code samples are readable |

## Results forms

### Hosted demo results (volunteers)

Copy this block into an email to [privacy@mudcast.org](mailto:privacy@mudcast.org) as plain
text, or adapt the short template in the
[screen-reader feedback guide](SCREEN-READER-FEEDBACK.md). A hosted volunteer does not need a
build number or commit: the operator adds the candidate revision when recording the result.
Leave the outcome blank for anything not done. Send no attachments, recordings, screenshots,
real game logs, or credentials.

```text
Hosted demo feedback (/?demo=1)
Tester (name or initials, as you prefer; leave blank if you do not want to say):
Date and approximate time:
Optional: screen reader and version, browser and version, operating system:
Speech rate and verbosity, if you are willing to say:
Speech modes tried (Off / Rooms & Highlights / All lines):

Step (H1-H11, or the five-minute guide steps) | pass / fail / unsure | What you heard or saw

Three things that got in your way most:
Would you use this to follow a game? What would have to change?
May we credit you, and how? (No is a complete answer.)
```

Hosted feedback is recorded as human feedback under B3. It does not by itself pass B3, validate
accessibility, or close the human-test box; a reviewer still has to record it against the exact
candidate and follow up unresolved issues.

### Local fallback results (developers)

Copy one block per combination. Leave the outcome blank for anything not done.

```text
Tester (name or initials, as you prefer):
Date:
Build or commit:
System, browser and version:
Assistive technology and version, speech rate, verbosity:

Step | pass / fail / unsure | What you heard or saw

Three things that got in your way most:
Would you use this to follow a game? What would have to change?

May we credit you, and how?
```

A signed-off result needs a named or initialled tester, a date and a build. Nobody should fill this form in on
another person's behalf, and automated results do not count.
