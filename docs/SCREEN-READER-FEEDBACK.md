# Five-minute screen-reader feedback

A short, optional first look at the hosted demo. The [full walkthrough](AT-WALKTHROUGH.md) covers
much more.

**Status: no screen-reader user has validated this guide or signed off the player.** Automated
tests check the text the page offers to a screen reader. They cannot tell what you will hear.
Feedback from this guide is one person's experience. It is not approval, certification, or proof
that MUDcast is accessible, and the human test stays tracked separately until a reviewer records
and reviews real results (see [B3 in the acceptance checklist](ACCEPTANCE.md#b-hosted-product)).

## Invitation

> **Do you use a screen reader? Could you spare five minutes for MUDcast?**
>
> MUDcast is a text player for watching MUDs, the text games, live or as replays. We want to know
> how it sounds with a real screen reader, including what is annoying or does not work.
>
> You would listen to a short invented game that plays in your browser, on a phone or a computer.
> You do not need a MUDcast account, a game account, any MUD experience, or any installation or
> download. You only need the browser and screen reader you already use.
>
> Taking part is voluntary. Skip anything, stop whenever you like, and share only what
> you want to. "I gave up at step 2" is useful feedback.

## Before you start

1. Open <https://mudcast.org/demo> in your usual browser, on a phone or a computer.
   The main heading is **Synthetic demo**. If the page does not load, asks you to sign in, or asks
   you to install or download something, stop there and tell us that by email below. Do not install
   anything to work around it. That is a finding, not a problem with your setup.
2. Keep your usual screen-reader settings and speech rate.

The hosted demo is opened to volunteers only after the other opening checks pass and the operator
records the invitation in [B3](ACCEPTANCE.md#b-hosted-product). If you were sent this guide by
someone, they are inviting you to try it once that has happened.

### How the demo works

- It is a short scripted story, not a live game. A character called Wren crosses a bridge, meets a
  ferryman and has two fights. No person or AI is playing.
- It lasts 74 seconds, a little over a minute, then stops. It does not repeat by itself.
- It usually starts as soon as the page opens, so you may miss the beginning. That is fine: the
  steps below start it again.
- The button that starts it is just after the player. Its name changes: **Restart demo** while the
  story is playing, **Replay demo** once it has ended, or **Start demo** if it is waiting for you,
  for example because your device asks for reduced motion, or because the page opened in a
  background tab. This guide calls it the **start button**. It always plays from the beginning.
  Use it as often as you like. A failed load shows **Try again** instead.

### Finding the controls

Reading down the page, you meet these in order. You will also meet two more buttons near **Keys**.
One is HUD. The other is Aa for reading settings. Ignore both for this guide. After
**Screen-reader speech mode** you may meet **Load .mcast file**. Ignore that button too.
Keep moving to find the start button.

1. The main heading, **Synthetic demo**.
2. The **Keys** button. It opens a small window with buttons that speak on request.
3. The game text, named **Demo MUD terminal output**.
4. The **Pause** button.
5. The **Screen-reader speech mode** list. On screen its label is just "Speech".
6. The start button.

Press buttons and choose from the list the way you normally do. On a phone that is usually a
double tap. You do not need a keyboard or any MUDcast shortcuts. On a computer, shortcuts such as
`Alt+P` for **Pause** are an alternative. If one clashes with your screen reader or browser, that
is useful feedback. Use the button instead and move on.

## Five steps

The words in quotation marks are what the page offers to your screen reader. If you hear something
else, or nothing, that is a finding about MUDcast, not a mistake by you. Move on whenever you like.

1. **Hear the story in brief.** Set **Screen-reader speech mode** to **Rooms & Highlights**.
   The page offers "Speech mode: rooms and highlights".
   Now press the start button and listen until "Demo ended."
   The page offers "The Old Bridge" almost at once, then "Fighting a marsh troll." and
   "Combat over." After a quiet stretch come "Ferry Landing", "The Drowned Chapel", a second
   fight, and "Ferry Landing" again. The rest of the game text is not read out.
   Tell us if the first room name was cut off, or if the quiet stretches were confusing.
2. **Ask where you are, and how the character is doing.** Press the start button. Wait until you
   hear The Old Bridge. Then go to **Keys** and press it. In the window that opens, press
   **Speak Room**. The page offers the room, the area and the exits, such as
   "The Old Bridge, in Fenwick. Exits: e, w." Spoken exits use single letters, such as e and w.
   The transcript spells directions out in full words.
   Then press **Speak Vitals**. The page offers three numbers, such as
   "Hit points 64 of 120. Mana 42 of 60. Move 87 of 90." During a fight it adds the opponent.
   Your room and numbers depend on how far the story has got.
   Press **Close shortcuts dialog** when you are done. Skip **Speak AI**: this demo has no AI, so
   its only answer is "No AI decision trace available."
3. **Pause and catch up.** Press the start button, then go to **Pause** and press it. Wait about
   twenty seconds, then press the same button, now named **Catch up**.
   The page offers "Demo paused", then stays quiet while you wait, then says "Resumed demo."
   and how many new lines arrived while you were paused. If the story runs out first, you also
   get "Demo ended." and **Catch up** still works.
4. **Hear everything.** Set **Screen-reader speech mode** to **All lines**, press the start
   button, and listen for as long as you like.
   Tell us whether whole lines arrived in order, or whether speech fell behind, repeated
   itself, cut itself off, or was simply too much. You may hear a line such as "2 lines skipped."
   That note means speech dropped lines to catch up. If you hear that, note how it sounded.
5. **Read back.** Set speech to **Off**. Find **Demo MUD terminal output** and read a few lines at
   your own pace. The text stays there after the story ends. Look for a room name, a line of exits,
   a fight line, and a line such as "64H 42M 87V", which is the character's health, mana and
   movement. Tell us whether reading line by line, in order, was easy to follow.

That is enough. You do not need to test sign-in, pairing, saving clips, or any other part of
the site for this guide.

## What to tell us

Copy this block into an email, answer any of it in your own words, and delete the rest:

```text
Subject: Screen-reader demo feedback

Date and time I listened:
Which steps worked, and where did I get stuck or stop?
What I heard that was missing, repeated, cut off or too much:
What one change would help me most?
Optional: my screen reader, browser and operating system, and their versions:
```

Send it as plain text by email to
[privacy@mudcast.org](mailto:privacy@mudcast.org). You do not need a GitHub or MUDcast account
for this. Please send text only: no attachments, screenshots, or recordings.

If you already use GitHub and are happy for your answers to be public under your account name,
you can [open an issue](https://github.com/mudcast/mudcast/issues) instead. Public issues are
visible to everyone, so keep them to the same plain-text answers above.

If you think you found a security problem, do not put details in demo feedback. Follow the
separate private process in [`SECURITY.md`](../SECURITY.md) instead.

## Your privacy

- The game, character, and text are invented and labelled synthetic. Watching the demo needs
  no sign-in. Like any website visit, opening the page sends the host the normal request and
  network details needed to deliver it. The hub code stores no viewer identity for watching.
  See the [data inventory](DATA-INVENTORY.md) and the site's privacy notice for details.
- Only what you choose to send by email reaches us. Your email provider processes the message
  under its own terms, just as it would any other email.
- The browser remembers your speech mode, font size, and line spacing for this page on your
  own computer. Set speech to **Off**, or clear the site's data, if you do not want that.
- Please leave out your full name and contact details (beyond the email address your message
  comes from), health information or explanations of why you use a screen reader, recordings,
  screenshots, and any real game logs, messages, passwords, tokens, or pairing codes. You
  never need credentials for this test, and nobody should ask for them.
- We will not name or quote you without asking first. Your feedback is one person's experience.
  We will not present it as approval, certification, or proof that MUDcast is accessible.

## Developer fallback (not needed for this guide)

If you are a developer, or the hosted demo is unavailable, the local walkthrough is unchanged:
run `node tests/at/server.mjs` from the top folder of a MUDcast copy (Node.js 22 or later, nothing
to install or build for this page), then open <http://127.0.0.1:8099/at/> and follow the
[full walkthrough](AT-WALKTHROUGH.md). Nontechnical volunteers do not need this fallback.
