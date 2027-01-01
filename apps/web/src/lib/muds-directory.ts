import type { MudInfo, StreamInfo } from "./types";

/** GET /v1/muds fields this view reads that the shared MudInfo type does not declare. */
export type DirectoryMud = MudInfo & {
  mssp?: Record<string, string>;
  last_crawled?: string;
};

/**
 * Slugs (lowercased) with a live stream the hub attributed to that domain.
 * Only `verified_mud` streams count: a typed game name, title or slug from an
 * unverified producer never marks or promotes a listing.
 */
export function liveMudSlugs(streams: unknown): Set<string> {
  const slugs = new Set<string>();
  if (!Array.isArray(streams)) return slugs;
  for (const stream of streams as (StreamInfo | null)[]) {
    if (stream?.state !== "live" || stream.capabilities?.verified_mud !== true) continue;
    if (typeof stream.mud === "string" && stream.mud) slugs.add(stream.mud.toLowerCase());
  }
  return slugs;
}

export function isMudLive(mud: MudInfo, live: ReadonlySet<string>): boolean {
  return mud.verified === true && Boolean(mud.slug) && live.has(mud.slug.toLowerCase());
}

/**
 * Latest broadcast start per live slug, hub-attributed only (same gate as
 * liveMudSlugs). A slug with no parseable started_at maps to null: live, but
 * its activity time is unknown and sorts last within the live group.
 */
export function liveMudActivity(streams: unknown): Map<string, number | null> {
  const activity = new Map<string, number | null>();
  if (!Array.isArray(streams)) return activity;
  for (const stream of streams as (StreamInfo | null)[]) {
    if (stream?.state !== "live" || stream.capabilities?.verified_mud !== true) continue;
    if (typeof stream.mud !== "string" || !stream.mud) continue;
    const slug = stream.mud.toLowerCase();
    const at = hubDate(stream.started_at)?.getTime() ?? null;
    const prev = activity.get(slug);
    if (prev === undefined || (at !== null && (prev === null || at > prev))) {
      activity.set(slug, at);
    }
  }
  return activity;
}

function compareText(a: string, b: string): number {
  return a < b ? -1 : a > b ? 1 : 0;
}

/**
 * Live first, then most recently started live broadcast; then games with a
 * recorded published broadcast (`last_broadcast_at`, written by the hub
 * only for verified streams that actually published), most recent first;
 * then name, then slug (LAUNCH-DECISIONS / PUBLIC-OPENING §5). `live` is
 * either the slug set from liveMudSlugs (no activity times known) or the
 * map from liveMudActivity; a live listing with an unknown start sorts
 * after timed live listings and before every non-live one. Player counts
 * do not rank, and broadcast activity counts only on verified listings —
 * an unverified record carrying a broadcast time never promotes.
 */
export function sortMuds<T extends MudInfo>(
  muds: readonly T[],
  live: ReadonlySet<string> | ReadonlyMap<string, number | null>,
): T[] {
  const name = (mud: T) => (mud.name || mud.domain || mud.slug || "").toLowerCase();
  // undefined = not live; null = live, start unknown; number = live since.
  const activityOf = (mud: T): number | null | undefined => {
    if (mud.verified !== true || !mud.slug) return undefined;
    const key = mud.slug.toLowerCase();
    if (live instanceof Map) return live.has(key) ? (live.get(key) ?? null) : undefined;
    return live.has(key) ? null : undefined;
  };
  // Hub-recorded last published broadcast; undefined = never published.
  const recentOf = (mud: T): number | undefined => {
    if (mud.verified !== true) return undefined;
    return hubDate(mud.last_broadcast_at)?.getTime() ?? undefined;
  };
  const compareRecent = (a: T, b: T): number => {
    const ra = recentOf(a);
    const rb = recentOf(b);
    if ((ra === undefined) !== (rb === undefined)) return ra === undefined ? 1 : -1;
    if (ra !== undefined && rb !== undefined && ra !== rb) return rb - ra;
    return 0;
  };
  return [...muds].sort((a, b) => {
    const aa = activityOf(a);
    const ab = activityOf(b);
    if ((aa === undefined) !== (ab === undefined)) return aa === undefined ? 1 : -1;
    if (aa !== undefined && ab !== undefined) {
      if (aa === null && ab !== null) return 1;
      if (aa !== null && ab === null) return -1;
      if (aa !== null && ab !== null && aa !== ab) return ab - aa;
      // Same (or equally unknown) live start: recorded activity breaks it.
      const recent = compareRecent(a, b);
      if (recent !== 0) return recent;
    } else {
      const recent = compareRecent(a, b);
      if (recent !== 0) return recent;
    }
    return compareText(name(a), name(b)) || compareText(a.slug || "", b.slug || "");
  });
}

/** Parses a hub timestamp; Go serializes "never" as year 1, which is not a date to show. */
export function hubDate(iso?: string): Date | null {
  if (!iso) return null;
  const date = new Date(iso);
  return Number.isNaN(date.getTime()) || date.getUTCFullYear() <= 1 ? null : date;
}

/**
 * Player count only when a crawl actually reported PLAYERS. The server sends
 * players_online: 0 for games it never polled.
 */
export function reportedPlayers(mud: DirectoryMud): number | null {
  const reported = Object.keys(mud.mssp ?? {}).some((key) => key.toUpperCase() === "PLAYERS");
  if (!reported || !hubDate(mud.last_crawled)) return null;
  return typeof mud.players_online === "number" ? mud.players_online : null;
}
