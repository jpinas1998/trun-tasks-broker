// trun shares out heavy jobs (tests, builds, scripts) so that they do not saturate the CPU. A
// single binary: client, daemon (`trun daemon`) and hook.
package main

import (
	"os"

	"trun/internal/cli"
)

func main() { os.Exit(cli.Main(os.Args)) }
