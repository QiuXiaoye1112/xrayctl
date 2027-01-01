package main

import (
	"os"

	"github.com/nulleaf/xrayctl/internal/cli"
	"github.com/nulleaf/xrayctl/internal/config"
	"github.com/nulleaf/xrayctl/internal/platform"
	"github.com/nulleaf/xrayctl/internal/ui"
)

func main() {
	paths := config.LoadFromEnv()
	term := ui.NewDefault()
	plat := platform.New(paths, platform.ExecRunner{})
	app := cli.NewApp(paths, plat, term)
	os.Exit(app.Dispatch(os.Args[1:]))
}
