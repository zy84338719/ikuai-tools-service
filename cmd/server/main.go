package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/zy84338719/ikuai-tools-service/cmd/server/bootstrap"
)

func main() {
	defaultCfg := os.Getenv("CONFIG_PATH")
	if defaultCfg == "" {
		defaultCfg = "configs/config.yaml"
	}
	cfgPath := flag.String("config", defaultCfg, "path to YAML configuration file")
	flag.Parse()

	if err := bootstrap.Run(*cfgPath); err != nil {
		fmt.Fprintf(os.Stderr, "ikuai-tools-service exited with error: %v\n", err)
		os.Exit(1)
	}
}
