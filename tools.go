//go:build tools

// Keeps golang.org/x/mobile in go.mod (go mod tidy, run by wails dev, would drop it);
// scripts/build-android.sh needs it for gomobile bind.
package main

import _ "golang.org/x/mobile/bind"
