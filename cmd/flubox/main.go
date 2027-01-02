package main

import (
	"os"

	"github.com/nulleaf/flubox/internal/cli"
	"github.com/nulleaf/flubox/internal/config"
	"github.com/nulleaf/flubox/internal/platform"
	"github.com/nulleaf/flubox/internal/ui"
)

func main() {
	paths := config.LoadFromEnv()
	term := ui.NewDefault()
	plat := platform.New(paths, platform.ExecRunner{})
	app := cli.NewApp(paths, plat, term)
	os.Exit(app.Dispatch(os.Args[1:]))
}
