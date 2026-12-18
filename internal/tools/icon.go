package tools

import (
	"encoding/base64"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const (
	// iconMIMEType is the media type of the embedded icon.
	iconMIMEType = "image/svg+xml"
	// iconSizeAny is the MCP size hint for scalable formats such as SVG.
	iconSizeAny = "any"
	// iconSVG is the same icon as site/public/favicon.svg. Keep
	// both in sync. It is inlined as a data URI so clients show it without
	// fetching a URL, which works for self-hosted instances too.
	iconSVG = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 32 32"><rect width="32" height="32" rx="8" fill="#2340c7"/><path d="M8 7h16a3 3 0 0 1 3 3v9a3 3 0 0 1-3 3H15.5L10 26.5V22H8a3 3 0 0 1-3-3v-9a3 3 0 0 1 3-3z" fill="#ffffff"/><rect x="9" y="11" width="12" height="2" rx="1" fill="#2340c7"/><rect x="9" y="15.5" width="8" height="2" rx="1" fill="#9db0ee"/><circle cx="25.5" cy="7" r="4" fill="#2fd18b" stroke="#2340c7" stroke-width="1.5"/></svg>`
)

// serverIcons returns the icons advertised in the server's implementation info.
func serverIcons() []mcp.Icon {
	return []mcp.Icon{{
		Source:   "data:" + iconMIMEType + ";base64," + base64.StdEncoding.EncodeToString([]byte(iconSVG)),
		MIMEType: iconMIMEType,
		Sizes:    []string{iconSizeAny},
	}}
}
