<!-- Adapted from https://github.com/huntabyte/shadcn-svelte/tree/main/docs/src/lib/registry/ui/button
     MIT license in LICENSE.md. Uses the site CSS instead of Tailwind. -->
<script lang="ts" module>
  import type { HTMLButtonAttributes, HTMLAnchorAttributes } from "svelte/elements";
  export type ButtonProps = HTMLButtonAttributes & HTMLAnchorAttributes & {
    ref?: HTMLButtonElement | HTMLAnchorElement | null;
    variant?: "default" | "ghost";
  };
</script>

<script lang="ts">
	let {
		class: className,
		variant = "default",
		ref = $bindable(null),
		href = undefined,
		type = "button",
		disabled,
		children,
		...restProps
	}: ButtonProps = $props();
</script>

{#if href}
	<a
		bind:this={ref}
		data-slot="button"
		class={[variant === "default" && "btn btn-primary", className]}
		data-variant={variant}
		href={disabled ? undefined : href}
		aria-disabled={disabled}
		role={disabled ? "link" : undefined}
		tabindex={disabled ? -1 : undefined}
		{...restProps}
	>
		{@render children?.()}
	</a>
{:else}
	<button
		bind:this={ref}
		data-slot="button"
		class={[variant === "default" && "btn btn-primary", className]}
		data-variant={variant}
		{type}
		{disabled}
		{...restProps}
	>
		{@render children?.()}
	</button>
{/if}
