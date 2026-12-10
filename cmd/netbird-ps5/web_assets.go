package main

import _ "embed"

//go:embed assets/dashboard.html
var webHTML string

//go:embed assets/dashboard.css
var webCSS string

//go:embed assets/dashboard.js
var webJS string
