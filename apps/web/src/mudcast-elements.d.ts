import type { HTMLAttributes } from "svelte/elements";
import type { MudcastPlayerElement } from "./lib/types";

declare module "svelte/elements" {
  interface SvelteHTMLElements {
    "mudcast-player": HTMLAttributes<MudcastPlayerElement> & {
      theme?: string;
      "stream-id"?: string;
      "hub-url"?: string;
      "external-clip-controls"?: boolean;
    };
  }
}

export {};
