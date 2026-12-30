package main

import (
	"os"

	"github.com/QiuXiaoye1112/xrayctl/internal/cli"
	"github.com/QiuXiaoye1112/xrayctl/internal/config"
	"github.com/QiuXiaoye1112/xrayctl/internal/platform"
	"github.com/QiuXiaoye1112/xrayctl/internal/ui"
)

func main() {
	paths := config.LoadFromEnv()
	term := ui.NewDefault()
	plat := platform.New(paths, platform.ExecRunner{})
	app := cli.NewApp(paths, plat, term)
	os.Exit(app.Dispatch(os.Args[1:]))
}
