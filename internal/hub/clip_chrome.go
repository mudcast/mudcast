package hub

import _ "embed"

// Trusted static site chrome for the saved clip page, generated from
// apps/shared by scripts/sync-clip-chrome.mjs. Never interpolate data into it.
var (
	//go:embed clip_chrome.css
	clipChromeCSS string
	//go:embed clip_chrome_header.html
	clipChromeHeader string
	//go:embed clip_chrome_footer.html
	clipChromeFooter string
)
