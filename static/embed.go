// Package static embeds the browser assets served by the web server.
package static

import "embed"

// FS holds the page templates and scripts.
//
//go:embed *.html *.js *.css
var FS embed.FS
