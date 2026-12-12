// Package static embeds the browser assets served by the web server.
package static

import "embed"

// FS holds the page templates, scripts, stylesheet and fonts.
//
//go:embed *.html *.js *.css *.woff2
var FS embed.FS
