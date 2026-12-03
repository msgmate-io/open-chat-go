// Copyright 2026 The Open-Chat Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package main is the entry point of the Open-Chat application.
// Most of Open-Chats' functionality is provided through integrations,
// which can be plugged in by adding their import below.
//
// There is no need to modify the Open-Chat source code to customize your
// builds. You can easily build a custom Caddy with these simple steps:
//
//  1. Copy this file (main.go) into a new folder
//  2. Edit the imports below to include the integrations you want plugged in
//  3. Run `go mod init backend`
//  4. Build the assets
//  5. Run `go install` or `go build` - you now have a custom binary!
//
// Or you can use oc-builder which does it all for you as a command:
// https://not.decided.yet/open-chat/oc-builder
package main

import (
	_ "time/tzdata"

	ocscmd "backend"
	// plug in Open-Chat integrations here
	//_ "codeberg.org/glamoroususername/coolintegration"
)

func main() {
	ocscmd.Main()
}
