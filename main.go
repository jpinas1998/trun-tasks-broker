// trun reparte los trabajos pesados (tests, builds, scripts) para que no
// saturen la CPU. Un solo binario: cliente, daemon (`trun daemon`) y hook.
package main

import (
	"os"

	"trun/internal/cli"
)

func main() { os.Exit(cli.Main(os.Args)) }
