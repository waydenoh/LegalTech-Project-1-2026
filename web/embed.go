package web

import _ "embed"

//go:embed index.html
var IndexHTML []byte

//go:embed icon.png
var IconPNG []byte

//go:embed favicon.ico
var FaviconICO []byte
