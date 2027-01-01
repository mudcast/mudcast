// A synthetic hub that lives in the page: replaces WebSocket and the clip POST so
// the real player and app can be exercised with no server, stream or account.
// Everything it sends is invented. Driven by window.testHub.
(() => {
  const sockets = new Set();
  const META = {
    title: "Synthetic broadcast", mud: "synth.example", mud_name: "Synth MUD", character: "Tester",
    broadcaster: "tester", broadcaster_type: "ai", agent: { name: "Tester", goal: "Cross the market" },
    capabilities: { privacy_mode: "none" }, retention: { allow_clips: true },
  };
  const ROOMS = [
    { num: 1, name: "Market Square", zone: "Old Town", exits: { n: 2, e: 3 } },
    { num: 2, name: "The Night Bakery", zone: "Old Town", exits: { s: 1 } },
  ];
  const SCRIPT = [
    "Stalls crowd the cobbles, and the smell of bread drifts over from the quay.",
    "A fountain drips here.",
    "A baker says, 'Three coppers for the last one.'",
    "You slash the straw target.",
    "You slash the straw target.",
    "The straw target sways.",
  ];
  let seq = 0, mask = "none", offline = false, timer = null, step = 0, room = 0;
  const gmcp = { "Char.Vitals": { hp: 88, maxhp: 100, mana: 34, maxmana: 40, mv: 52, maxmv: 60 }, "Room.Info": ROOMS[0] };

  const emit = (socket, message) =>
    socket.dispatchEvent(new MessageEvent("message", { data: JSON.stringify(message) }));
  const frame = (code, data) => {
    seq += 1;
    for (const socket of sockets) emit(socket, { type: "frame", frame: { seq, code, data } });
  };

  window.WebSocket = class extends EventTarget {
    constructor() {
      super();
      sockets.add(this);
      setTimeout(() => {
        if (!sockets.has(this)) return;
        if (offline) return this.lose();
        this.dispatchEvent(new Event("open"));
        emit(this, { type: "init", init: {
          meta: META, state: "live", mask, effective_delay_sec: 30, last_seq: seq, viewer_count: 1,
          scrollback: mask === "blackout" ? [] : ["\x1b[1;36mMarket Square\x1b[0m\r\n", "The market is quiet.\r\n"], gmcp_latest: gmcp,
        } });
      }, 50);
    }
    lose() { sockets.delete(this); this.dispatchEvent(new Event("close")); }
    send() {}
    close() { sockets.delete(this); }
  };

  const realFetch = window.fetch.bind(window);
  window.fetch = async (url, options = {}) => {
    const { pathname } = new URL(String(url), location.href);
    if (options.method === "POST" && pathname.endsWith("/clips")) {
      await new Promise((r) => setTimeout(r, 600));
      return new Response(JSON.stringify({ clip_id: "clip1", clip_url: "/clip/clip1" }), { status: 201 });
    }
    return realFetch(url, options);
  };

  const hub = {
    line: (text) => frame("o", `${text}\r\n`),
    lines: (n) => { for (let i = 1; i <= n; i++) hub.line(`Line ${i} of ${n}: ${SCRIPT[i % SCRIPT.length]}`); },
    flow: (on) => {
      clearInterval(timer);
      timer = on ? setInterval(() => hub.line(SCRIPT[step++ % SCRIPT.length]), 1500) : null;
    },
    move: () => {
      room = 1 - room;
      gmcp["Room.Info"] = ROOMS[room];
      frame("g", { pkg: "Room.Info", data: ROOMS[room] });
      hub.line(`\x1b[1;36m${ROOMS[room].name}\x1b[0m`);
    },
    fight: (target, condition = "has a few scratches") =>
      frame("g", { pkg: "Char.Combat", data: target ? { fighting: true, target, condition } : { fighting: false } }),
    vitals: (hp) => frame("g", { pkg: "Char.Vitals", data: { ...gmcp["Char.Vitals"], hp } }),
    decide: () => frame("a", { step: 1, choice: "north", candidates: ["north", "east"], note: "The bakery is north." }),
    marker: () => frame("m", { label: "Synthetic marker" }),
    mask: (value) => { mask = value; frame("s", { mask: value }); },
    panic: () => { mask = "blackout"; frame("p", {}); },
    drop: (ms) => {
      offline = true;
      for (const socket of [...sockets]) socket.lose();
      setTimeout(() => { offline = false; }, ms);
    },
    end: () => { hub.flow(false); frame("x", { reason: "stopped" }); },
    reset: () => { hub.flow(false); mask = "none"; offline = false; },
    /** A .mcast replay with one numbered line a second. */
    replay: (seconds) => [
      { mcast: "0.2", title: `Synthetic ${seconds}-second replay`, mud_name: "Synth MUD", character: "Tester" },
      { dt_ms: 0, code: "g", data: { pkg: "Room.Info", data: ROOMS[0] } },
      { dt_ms: 0, code: "g", data: { pkg: "Char.Vitals", data: gmcp["Char.Vitals"] } },
      ...Array.from({ length: seconds }, (_, i) => ({ dt_ms: 1000, code: "o", data: `Replay line ${i + 1}.\r\n` })),
    ].map((l) => JSON.stringify(l)).join("\n"),
  };
  window.testHub = hub;
})();
