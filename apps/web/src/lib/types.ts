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
  state?: string;
  capabilities?: StreamCapabilities;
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
  telnet?: string;
  telnet_tls?: string;
  play_url?: string;
  live_url?: string;
  live_streams?: number;
}

export interface AuthUser {
  handle?: string;
  display_name?: string;
  avatar_url?: string;
  provider?: string;
}

export interface AuthMeResponse {
  authenticated: boolean;
  user?: AuthUser;
  providers?: string[];
  dev_fallback?: boolean;
}

export interface MudcastPlayerElement extends HTMLElement {
  streamId?: string;
  loadStream?: (streamId: string, hubUrl?: string) => void;
  loadReplay?: (ndjsonText: string, options?: { autoplay?: boolean }) => void;
  focusTerminal?: () => void;
  disconnect?: () => void;
}
