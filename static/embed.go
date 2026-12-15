// Package static embeds the browser assets served by the web server.
package static

import "embed"

// FS holds the page templates, scripts, stylesheet, fonts and favicon.
//
//go:embed *.html *.js *.css *.woff2 *.svg
var FS embed.FS
