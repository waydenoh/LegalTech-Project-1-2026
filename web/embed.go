package web

import "embed"

//go:embed index.html
var IndexHTML []byte

//go:embed icon.png
var IconPNG []byte

//go:embed favicon.ico
var FaviconICO []byte

//go:embed icons
var IconsFS embed.FS
