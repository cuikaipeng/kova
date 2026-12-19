// Kova-server is the server build of Kova: kovad and the kova CLI,
// without the app, for a machine whose sessions Kova on another one shows
// (Settings › Hosts), as a Linux box with no display. It installs in
// ~/.local with install-server.sh, which runs kovad as a service, and
// updates itself (kova daemon update, or the app's Update Kova).
//
// Its version comes with the build:
//
//	go build -ldflags "-X main.version=2.1.0 -X github.com/egoist/mygo.production=1" -o kova ./cmd/kova-server
package main

import (
	"fmt"
	"os"

	"github.com/egoist/mygo"

	"kero/internal/build"
	"kero/internal/cli"
	"kero/internal/daemon"
)

// version is the version of Kova this build is of, set with -ldflags.
var version = "dev"

func main() {
	build.Server = true
	mygo.App.SetVersion(version)
	if len(os.Args) > 1 && os.Args[1] == "__kovad" {
		if err := daemon.Run(daemon.Options{}); err != nil {
			fmt.Fprintln(os.Stderr, "kovad:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) < 2 {
		os.Exit(cli.Run([]string{"help"}))
	}
	if !cli.IsCommand(os.Args[1]) {
		fmt.Fprintf(os.Stderr, "kova: unknown command %q (see kova help)\n", os.Args[1])
		os.Exit(2)
	}
	os.Exit(cli.Run(os.Args[1:]))
}
