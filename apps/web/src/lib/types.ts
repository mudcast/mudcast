export type ThemeChoice = "dark" | "light" | "high-contrast";

export type NavView = "live" | "clips" | "muds" | "devkit";

export type StreamFilter = "all" | "human" | "ai";

export interface StreamCapabilities {
  verified_mud?: boolean;
  privacy_mode?: string;
  delay_enforced?: boolean;
  [key: string]: unknown;
}

export interface StreamInfo {
  stream_id: string;
  title?: string;
  character?: string;
  broadcaster?: string;
  broadcaster_type?: "human" | "ai" | string;
  mud?: string;
  mud_name?: string;
  slug?: string;
  room_name?: string;
  zone_name?: string;
  viewer_count?: number;
  effective_delay_sec?: number;
  play_url?: string;
  started_at?: string;
  state?: string;
  capabilities?: StreamCapabilities;
  /** Hub-bound: "public" | "unlisted". The live list only ever carries public
   *  streams; "unlisted" arrives through the by-id lookup of a share link. */
  visibility?: "public" | "unlisted" | string;
  retention?: { allow_clips?: boolean; allow_vod?: boolean };
}

export interface ClipInfo {
  clip_id: string;
  title?: string;
  character?: string;
  broadcaster?: string;
  broadcaster_type?: "human" | "ai" | string;
  mud?: string;
  mud_name?: string;
  duration_ms?: number;
  frame_count?: number;
  created_at?: string;
  clip_url?: string;
  /** Only on the save response's record: a clip cut from an unlisted stream. */
  unlisted?: boolean;
  visibility?: "public" | "unlisted" | string;
}

export interface MudInfo {
  slug: string;
  name?: string;
  domain?: string;
  verified?: boolean;
  players_online?: number;
  min_delay_sec?: number;
  privacy_mode?: string;
  delay_enforced?: boolean;
  policy_checked_at?: string;
  /** Hub-recorded time of the last published verified broadcast for this game. */
  last_broadcast_at?: string;
  declaration_checked_at?: string;
  declaration_failures?: number;
  /** Set after three consecutive failed daily declaration checks. The listing stays listed pending human review. */
  declaration_needs_review?: boolean;
  mssp?: Record<string, string>;
  last_crawled?: string;
  telnet?: string;
  telnet_tls?: string;
  play_url?: string;
  live_url?: string;
  live_streams?: number;
}

/**
 * The only identity field the UI keeps from /auth/me: the public handle.
 * Provider-side profile data (display name, avatar URL, provider subject,
 * email) is never read or rendered here, so no remote profile image is
 * ever requested and no provider name is shown as the user's name.
 * The stable private provider principal stays server-side for enforcement.
 */
export interface AuthUser {
  handle?: string;
}

export interface AuthMeResponse {
  authenticated: boolean;
  user?: AuthUser;
  providers?: string[];
  dev_fallback?: boolean;
}

export interface MudcastPlayerElement extends HTMLElement {
  streamId?: string;
  loadStream?: (streamId: string, hubUrl?: string, options?: { synthetic?: boolean }) => void;
  loadReplay?: (ndjsonText: string, options?: { autoplay?: boolean }) => void;
  focusTerminal?: () => void;
  disconnect?: () => void;
}
