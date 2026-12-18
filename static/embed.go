// Package static embeds the browser assets served by the web server.
package static

import "embed"

// FS holds the page templates, scripts, stylesheet, fonts, favicon and Home Screen icon.
//
//go:embed *.html *.js *.css *.woff2 *.svg *.png
var FS embed.FS
