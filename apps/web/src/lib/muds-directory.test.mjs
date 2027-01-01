import { describe, it } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { hubDate, isMudLive, liveMudActivity, liveMudSlugs, reportedPlayers, sortMuds } from "./muds-directory.ts";

const stream = (mud, extra = {}) => ({
  stream_id: mud,
  mud,
  state: "live",
  capabilities: { verified_mud: true },
  ...extra,
});
const listing = (slug, name, extra = {}) => ({ slug, name, verified: true, ...extra });

describe("liveMudSlugs", () => {
  it("counts only live, hub-verified streams", () => {
    const live = liveMudSlugs([
      stream("Alpha"),
      stream("typed", { capabilities: { verified_mud: false } }),
      stream("nocaps", { capabilities: undefined }),
      stream("gone", { state: "ended" }),
      stream("dropped", { state: "reconnecting" }),
      stream("early", { state: "starting" }),
      null,
    ]);
    assert.deepEqual([...live], ["alpha"]);
  });

  it("ignores typed display names and malformed payloads", () => {
    const live = liveMudSlugs([stream("other", { mud_name: "Alpha", slug: "alpha" })]);
    assert.equal(isMudLive(listing("alpha", "Alpha"), live), false);
    assert.equal(liveMudSlugs({ streams: [] }).size, 0);
  });

  it("never marks an unverified listing live", () => {
    assert.equal(isMudLive(listing("a", "A", { verified: false }), new Set(["a"])), false);
  });
});

describe("sortMuds", () => {
  const muds = [
    listing("b2", "beta", { players_online: 90 }),
    listing("z", "Zulu"),
    listing("b1", "Beta"),
    listing("a", "Alpha", { verified: false }),
  ];

  it("puts live first, then name and slug, ignoring counts", () => {
    const sorted = sortMuds(muds, new Set(["z"]));
    assert.deepEqual(sorted.map((mud) => mud.slug), ["z", "a", "b1", "b2"]);
  });

  it("is independent of input order and leaves the input alone", () => {
    const before = muds.map((mud) => mud.slug);
    const reversed = sortMuds([...muds].reverse(), new Set());
    assert.deepEqual(reversed, sortMuds(muds, new Set()));
    assert.deepEqual(muds.map((mud) => mud.slug), before);
  });
});

describe("liveMudActivity and recency sort (B4)", () => {
  const at = (iso) => ({ started_at: iso });

  it("keeps the latest verified-live start per mud and ignores spoofed claims", () => {
    const activity = liveMudActivity([
      stream("Alpha", at("2026-12-01T00:00:00Z")),
      stream("alpha", at("2026-12-03T00:00:00Z")),
      stream("alpha", at("2026-12-02T00:00:00Z")),
      // Typed name/slug and a newer start on an unverified stream: no promotion.
      stream("typed", { ...at("2026-12-09T00:00:00Z"), capabilities: { verified_mud: false } }),
      stream("gone", { ...at("2026-12-09T00:00:00Z"), state: "ended" }),
      stream("notime"),
      stream("garbage", at("nope")),
      stream("zero", at("0001-01-01T00:00:00Z")),
      null,
    ]);
    assert.equal(activity.get("alpha"), Date.parse("2026-12-03T00:00:00Z"));
    assert.equal(activity.has("typed"), false);
    assert.equal(activity.has("gone"), false);
    for (const slug of ["notime", "garbage", "zero"]) assert.equal(activity.get(slug), null, slug);
    assert.equal(liveMudActivity({ streams: [] }).size, 0);
    assert.equal(liveMudActivity(undefined).size, 0);
  });

  it("orders live by recency, unknown starts last in the live group, then name and slug", () => {
    const games = [
      listing("a", "Alpha"),
      listing("b", "Beta"),
      listing("c", "Charlie"),
      listing("d", "Delta"),
      listing("e", "Echo", { verified: false }),
    ];
    const activity = new Map([
      ["b", Date.parse("2026-12-01T00:00:00Z")],
      ["d", Date.parse("2026-12-05T00:00:00Z")],
      ["c", null],
      ["e", Date.parse("2026-12-09T00:00:00Z")], // unverified listing never counts live
    ]);
    assert.deepEqual(
      sortMuds(games, activity).map((mud) => mud.slug),
      ["d", "b", "c", "a", "e"],
    );
    // A plain slug set still works: live group by name, no recency known.
    assert.deepEqual(
      sortMuds(games, new Set(["c", "b"])).map((mud) => mud.slug),
      ["b", "c", "a", "d", "e"],
    );
  });
});

describe("recently streamed tier (hub-recorded last_broadcast_at)", () => {
  const streamed = (slug, name, iso, extra = {}) =>
    listing(slug, name, { last_broadcast_at: iso, ...extra });

  it("orders live, then most recently streamed, then name — players ignored", () => {
    const games = [
      streamed("old", "Oldstream", "2026-12-01T00:00:00Z"),
      listing("never", "Aardvark Never", { players_online: 99999 }),
      streamed("new", "Newstream", "2026-12-05T00:00:00Z"),
      listing("liveunknown", "Live Unknown"),
      listing("livenew", "Live New"),
    ];
    const activity = new Map([
      ["livenew", Date.parse("2026-12-06T00:00:00Z")],
      ["liveunknown", null],
    ]);
    assert.deepEqual(
      sortMuds(games, activity).map((mud) => mud.slug),
      ["livenew", "liveunknown", "new", "old", "never"],
    );
  });

  it("never promotes an unverified listing or a zero broadcast time", () => {
    const games = [
      streamed("spoof", "Spoof", "2026-12-09T00:00:00Z", { verified: false }),
      streamed("zero", "Aaron Zero", "0001-01-01T00:00:00Z"),
      listing("plain", "Plain"),
      streamed("real", "Real", "2026-12-02T00:00:00Z"),
    ];
    assert.deepEqual(
      sortMuds(games, new Map()).map((mud) => mud.slug),
      ["real", "zero", "plain", "spoof"],
    );
  });

  it("breaks a live-start tie on recorded broadcast activity", () => {
    const games = [
      streamed("b", "Beta", "2026-12-03T00:00:00Z"),
      streamed("a", "Alpha", "2026-12-04T00:00:00Z"),
    ];
    const activity = new Map([
      ["a", Date.parse("2026-12-06T00:00:00Z")],
      ["b", Date.parse("2026-12-06T00:00:00Z")],
    ]);
    assert.deepEqual(sortMuds(games, activity).map((mud) => mud.slug), ["a", "b"]);
  });
});

describe("legacy standalone viewer (web/index.html source contract)", () => {
  const legacy = readFileSync(new URL("../../../../web/index.html", import.meta.url), "utf8");

  it("shows a player count only for a crawl that reported PLAYERS with a real date", () => {
    assert.match(legacy, /function reportedPlayers\(m\)/);
    assert.match(legacy, /const online = reportedPlayers\(m\)/);
    assert.doesNotMatch(legacy, /\$\{m\.players_online\} online/);
    assert.match(legacy, /"PLAYERS"/);
    assert.match(legacy, /last_crawled/);
  });

  it("tells submitters a listing needs operator approval instead of claiming it is live", () => {
    assert.match(legacy, /Domain check passed for/);
    assert.match(legacy, /need operator approval before they appear/);
    assert.doesNotMatch(legacy, /Verified \$\{/);
  });
});

describe("supplied facts only", () => {
  const crawled = "2026-12-01T00:00:00Z";

  it("treats Go's zero time and garbage as no date", () => {
    for (const value of [undefined, "", "nope", "0001-01-01T00:00:00Z"]) {
      assert.equal(hubDate(value), null);
    }
    assert.equal(hubDate(crawled)?.getUTCFullYear(), 2026);
  });

  it("shows a count only when a crawl reported PLAYERS, including a real zero", () => {
    assert.equal(reportedPlayers({ slug: "a", players_online: 0 }), null);
    assert.equal(reportedPlayers({ slug: "a", players_online: 0, mssp: {}, last_crawled: crawled }), null);
    assert.equal(
      reportedPlayers({ slug: "a", players_online: 0, mssp: { PLAYERS: "0" }, last_crawled: crawled }),
      0
    );
    assert.equal(
      reportedPlayers({ slug: "a", players_online: 4, mssp: { players: "4" }, last_crawled: "0001-01-01T00:00:00Z" }),
      null
    );
  });
});
