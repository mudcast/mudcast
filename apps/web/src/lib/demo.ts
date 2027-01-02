// The synthetic broadcast at /demo. Everything here is scripted: no person, game
// or hub is involved, and nothing leaves the page. An in-page socket feeds the
// script to the real <mudcast-player> as a live stream, so pausing, catching up,
// rewinding and speech are the same code a viewer uses on a real broadcast.
import type { MudcastPlayerElement } from "./types";

export const DEMO_STREAM_ID = "synthetic-demo";
// Reserved by RFC 2606 and never resolves. If the player ever stopped using the
// in-page socket, the demo would fail instead of reaching a hub.
export const DEMO_HUB_URL = "https://demo.invalid";

interface Vitals {
  hp: number;
  maxhp: number;
  mana: number;
  maxmana: number;
  mv: number;
  maxmv: number;
}

interface Room {
  num: number;
  name: string;
  zone: string;
  exits: Record<string, number>;
}

interface Beat {
  /** Milliseconds since the broadcast started. */
  at: number;
  /** What the character types at the waiting prompt; the rest follows REPLY_MS later. */
  cmd?: string;
  lines: string[];
  vitals?: Partial<Vitals>;
  room?: Room;
  /** Opponent and condition, or null when the fight ends. */
  combat?: { target: string; condition: string } | null;
}

export interface DemoFrame {
  at: number;
  seq: number;
  code: "o" | "g" | "x";
  data: unknown;
}

const sgr = (code: string) => (text: string) => `\x1b[${code}m${text}\x1b[0m`;
const place = sgr("1;36");
const exits = sgr("1;32");
const hit = sgr("1;33");
const hurt = sgr("1;31");
const spell = sgr("1;35");
const good = sgr("32");
const say = sgr("36");

const GATE: Room = { num: 1, name: "The Lantern Gate", zone: "Fenwick", exits: { e: 2 } };
const BRIDGE: Room = { num: 2, name: "The Old Bridge", zone: "Fenwick", exits: { e: 3, w: 1 } };
const LANDING: Room = { num: 3, name: "Ferry Landing", zone: "Fenwick", exits: { n: 4, w: 2 } };
const CHAPEL: Room = { num: 4, name: "The Drowned Chapel", zone: "Fenwick", exits: { s: 3 } };

const DIRECTIONS: Record<string, string> = { n: "north", e: "east", s: "south", w: "west" };
const look = (room: Room, ...description: string[]) => [
  place(room.name),
  ...description,
  exits(`[ Exits: ${Object.keys(room.exits).map((e) => DIRECTIONS[e]).join(" ")} ]`),
];

const START: Vitals = { hp: 120, maxhp: 120, mana: 60, maxmana: 60, mv: 88, maxmv: 90 };
const TROLL = "a marsh troll";
const SENTINEL = "a bone sentinel";

// How long a typed command waits for its answer, so a silent viewer sees the
// cause before the effect. Must be shorter than the gap to the next beat.
export const REPLY_MS = 450;

// The first 13 seconds are paced for a short silent video: a room change inside
// 3 seconds, one complete fight by 10, then a still screen until HOLD_UNTIL_MS.
export const HOLD_FROM_MS = 10_000;
export const HOLD_UNTIL_MS = 13_400;

const BEATS: Beat[] = [
  {
    at: 800, cmd: "east", room: BRIDGE, vitals: { mv: 87 },
    lines: [...look(BRIDGE, "Black water slides under mossy stone."), hurt("A marsh troll climbs over the rail!")],
  },
  {
    at: 3000, cmd: "kill troll", combat: { target: TROLL, condition: "has a few scratches" },
    lines: [hit("You slash the marsh troll across the arm.")],
  },
  {
    at: 4300, vitals: { hp: 97 }, combat: { target: TROLL, condition: "has a few scratches" },
    lines: [hurt("The marsh troll claws your shoulder!")],
  },
  {
    at: 5500, combat: { target: TROLL, condition: "is bleeding freely" },
    lines: ["You duck a wild swing.", hit("You slash the marsh troll hard.")],
  },
  {
    at: 6700, vitals: { hp: 64 }, combat: { target: TROLL, condition: "is bleeding freely" },
    lines: [hurt("The marsh troll slams you into the rail!")],
  },
  {
    at: 7900, cmd: "cast flame", vitals: { mana: 42 }, combat: { target: TROLL, condition: "is nearly dead" },
    lines: [spell("Fire leaps from your hand and wraps the marsh troll!")],
  },
  {
    at: 9200, combat: null,
    lines: [hit("You drive your blade home."), good("The marsh troll topples into the river.")],
  },

  { at: HOLD_UNTIL_MS, cmd: "say Is anyone there?", lines: [say("You say, 'Is anyone there?'")] },
  { at: 16_000, lines: [say("A voice calls from the fog, 'Over here! Mind the loose stones.'")] },
  {
    at: 19_000, cmd: "east", room: LANDING, vitals: { mv: 86 },
    lines: [...look(LANDING, "A flat boat knocks against the pilings."), "An old ferryman raises his lamp."],
  },
  { at: 22_500, lines: [say("The ferryman says, 'You're hurt. Drink this.'"), "The ferryman gives you a red potion."] },
  { at: 26_000, cmd: "drink potion", vitals: { hp: 104 }, lines: [good("Warmth spreads through your chest.")] },
  { at: 29_500, lines: [say("The ferryman says, 'My bell is in the chapel. Something guards it.'")] },
  {
    at: 33_500, cmd: "north", room: CHAPEL, vitals: { mv: 84 },
    lines: [...look(CHAPEL, "Pews lie half under water. A bronze bell hangs in the gloom."), hurt("A bone sentinel turns to face you.")],
  },
  {
    at: 37_000, cmd: "kill sentinel", combat: { target: SENTINEL, condition: "is in excellent condition" },
    lines: ["Your blade glances off the bone sentinel's shield."],
  },
  {
    at: 39_500, vitals: { hp: 81 }, combat: { target: SENTINEL, condition: "is in excellent condition" },
    lines: [hurt("The bone sentinel cuts your arm!")],
  },
  {
    at: 42_000, cmd: "cast flame", vitals: { mana: 24 }, combat: { target: SENTINEL, condition: "has some cracks" },
    lines: [spell("Fire rolls over the bone sentinel. Its shield splits!")],
  },
  {
    at: 44_500, vitals: { hp: 52 }, combat: { target: SENTINEL, condition: "has some cracks" },
    lines: [hurt("The bone sentinel drives you to your knees!")],
  },
  {
    at: 47_000, cmd: "cast mend", vitals: { hp: 78, mana: 9 }, combat: { target: SENTINEL, condition: "has some cracks" },
    lines: [good("Your wounds close.")],
  },
  {
    at: 49_500, combat: { target: SENTINEL, condition: "is falling apart" },
    lines: [hit("You strike the bone sentinel very hard.")],
  },
  {
    at: 52_000, vitals: { hp: 69 }, combat: { target: SENTINEL, condition: "is falling apart" },
    lines: [hurt("The bone sentinel grazes your side.")],
  },
  {
    at: 54_500, combat: null,
    lines: [hit("You shatter the bone sentinel."), good("The chapel is quiet.")],
  },
  { at: 58_500, cmd: "ring bell", lines: ["One clear note rolls out across the water."] },
  {
    at: 62_500, cmd: "south", room: LANDING, vitals: { mv: 82 },
    lines: [...look(LANDING, "A flat boat knocks against the pilings."), "The ferryman is already untying the rope."],
  },
  { at: 66_500, lines: [say("The ferryman says, 'I heard it. Climb in.'")] },
  { at: 70_000, cmd: "rest", vitals: { hp: 83, mana: 21, mv: 90 }, lines: ["You sit down in the boat and rest."] },
];

export const DEMO_DURATION_MS = 74_000;

/** The prompt the game shows; it always agrees with the vitals sent beside it. */
function prompt(v: Vitals): string {
  const color = v.hp < v.maxhp * 0.6 ? "33" : "32";
  return `${sgr(color)(String(v.hp))}H ${v.mana}M ${v.mv}V > `;
}

/** What a viewer joining at the start sees: the opening room, already on screen. */
export function demoInit() {
  return {
    meta: {
      title: "Synthetic demo: Ferry Bell", // fits one line of a 360px phone
      mud_name: "Scripted example",
      character: "Wren",
      capabilities: { verified_mud: false, privacy_mode: "none", delay_enforced: false },
      retention: { allow_clips: false, allow_vod: false },
      term: { cols: 80, rows: 24 },
    },
    state: "live",
    mask: "none",
    last_seq: 0,
    effective_delay_sec: 0,
    viewer_count: 0,
    scrollback: [
      ...look(GATE, "Rain drums on the arch. A lamp swings above the open gate.").map((line) => `${line}\n`),
      prompt(START),
    ],
    gmcp_latest: {
      "Char.Status": { level: 12, class: "wayfarer" },
      "Char.Vitals": START,
      "Room.Info": GATE,
    },
    recent_agent: [],
  };
}

/** The script as MCSP frames, each with the time it is published. */
export function demoFrames(): DemoFrame[] {
  const frames: DemoFrame[] = [];
  const push = (at: number, code: DemoFrame["code"], data: unknown) =>
    frames.push({ at, seq: frames.length + 1, code, data });
  let vitals = START;
  for (const beat of BEATS) {
    vitals = { ...vitals, ...beat.vitals };
    // The previous prompt is still open: the command, if any, is typed onto it.
    if (beat.cmd) push(beat.at, "o", beat.cmd);
    const at = beat.cmd ? beat.at + REPLY_MS : beat.at;
    push(at, "o", `\n${beat.lines.join("\n")}\n${prompt(vitals)}`);
    if (beat.room) push(at, "g", { pkg: "Room.Info", data: beat.room });
    if (beat.vitals) push(at, "g", { pkg: "Char.Vitals", data: vitals });
    if (beat.combat !== undefined) {
      push(at, "g", { pkg: "Char.Combat", data: beat.combat ? { fighting: true, ...beat.combat } : { fighting: false } });
    }
  }
  push(DEMO_DURATION_MS, "o", `\n${good("The demo is over. Nothing here was live.")}\n`);
  push(DEMO_DURATION_MS, "x", { reason: "demo finished" });
  return frames;
}

export interface DemoOptions {
  /** Show the opening scene and wait, without starting the broadcast. */
  hold?: boolean;
  onEnd?: () => void;
}

/** A WebSocket-shaped class that publishes the script and never touches the network. */
export function demoSocket({ hold = false, onEnd }: DemoOptions = {}) {
  return class DemoSocket extends EventTarget {
    #frames = demoFrames();
    #next = 0;
    #startedAt = 0;
    #timer: ReturnType<typeof setTimeout> | undefined;
    #closed = false;

    constructor(_url?: string) {
      super();
      // After the caller has added its listeners, but before the next paint.
      queueMicrotask(() => {
        if (this.#closed) return;
        this.dispatchEvent(new Event("open"));
        this.#message({ type: "init", init: demoInit() });
        if (hold) return;
        this.#startedAt = performance.now();
        this.#tick();
      });
    }

    send() {} // keepalive pings have nobody to go to

    close() {
      this.#closed = true;
      clearTimeout(this.#timer);
    }

    #message(envelope: unknown) {
      this.dispatchEvent(new MessageEvent("message", { data: JSON.stringify(envelope) }));
    }

    // Timed from the start, so a throttled background tab catches up as a real stream would.
    #tick() {
      const now = performance.now() - this.#startedAt;
      while (!this.#closed && this.#next < this.#frames.length && this.#frames[this.#next].at <= now) {
        const { seq, code, data } = this.#frames[this.#next++];
        this.#message({ type: "frame", frame: { seq, code, data } });
      }
      if (this.#next >= this.#frames.length) onEnd?.();
      else if (!this.#closed) {
        this.#timer = setTimeout(() => this.#tick(), Math.max(0, this.#frames[this.#next].at - now));
      }
    }
  };
}

/**
 * Starts the demo from the beginning in a real player. The player's client takes
 * its WebSocket class while loadStream runs, so the page's own is replaced for
 * that one synchronous call and always put back.
 */
export function playDemo(player: MudcastPlayerElement, options: DemoOptions = {}): void {
  if (typeof player.loadStream !== "function") throw new Error("Player is not ready");
  const original = globalThis.WebSocket;
  globalThis.WebSocket = demoSocket(options) as unknown as typeof WebSocket;
  try {
    player.loadStream(DEMO_STREAM_ID, DEMO_HUB_URL, { synthetic: true });
  } finally {
    globalThis.WebSocket = original;
  }
}

export function isDemoPath(pathname: string): boolean {
  return /^\/demo\/?$/.test(pathname);
}

/** The legacy alias: `/?demo=1`, however many other parameters the link carries. */
export function isDemoQuery(search: string): boolean {
  return new URLSearchParams(search).get("demo") === "1";
}

/**
 * Both demo addresses, campaign parameters included: the canonical `/demo`
 * (any query) and the legacy `/?demo=1` on the root path. Nothing else is the demo.
 */
export function isDemoRoute(pathname: string, search: string): boolean {
  return isDemoPath(pathname) || (pathname === "/" && isDemoQuery(search));
}
