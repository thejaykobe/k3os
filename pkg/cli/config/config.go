package config

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/thejaykobe/k3os/pkg/cc"
	"github.com/thejaykobe/k3os/pkg/config"
	"github.com/sirupsen/logrus"
	"github.com/urfave/cli"
)

var (
	initrd       = false
	bootPhase    = false
	installPhase = false
	dump         = false
	dumpJSON     = false
	firewallOnly = false
)

// Command `config`
func Command() cli.Command {
	return cli.Command{
		Name:      "config",
		Usage:     "configure k3OS",
		ShortName: "cfg",
		// Aliases: []string{
		// 	"ccapply",
		// },
		Flags: []cli.Flag{
			cli.BoolFlag{
				Name:        "initrd",
				Destination: &initrd,
				Usage:       "Run initrd stage",
			},
			cli.BoolFlag{
				Name:        "boot",
				Destination: &bootPhase,
				Usage:       "Run boot stage",
			},
			cli.BoolFlag{
				Name:        "install",
				Destination: &installPhase,
				Usage:       "Run install stage",
			},
			cli.BoolFlag{
				Name:        "firewall",
				Destination: &firewallOnly,
				Usage:       "Apply only k3os.firewall: regenerate and reload the rules without restarting k3s or touching the network",
			},
			cli.BoolFlag{
				Name:        "dump",
				Destination: &dump,
				Usage:       "Print current configuration",
			},
			cli.BoolFlag{
				Name:        "dump-json",
				Destination: &dumpJSON,
				Usage:       "Print current configuration in json",
			},
		},
		Before: func(c *cli.Context) error {
			if os.Getuid() != 0 {
				return fmt.Errorf("must be run as root")
			}
			return nil
		},
		Action: func(*cli.Context) error {
			if err := Main(); err != nil {
				logrus.Error(err)
				// Other modes keep their historical exit status of 0 on
				// error; a firewall-only apply is meant to be scripted.
				if firewallOnly {
					return cli.NewExitError("", 1)
				}
			}
			return nil
		},
	}
}

// Main `config`
func Main() error {
	cfg, err := config.ReadConfig()
	if err != nil {
		return err
	}

	if initrd {
		return cc.InitApply(&cfg)
	} else if bootPhase {
		return cc.BootApply(&cfg)
	} else if installPhase {
		return cc.InstallApply(&cfg)
	} else if firewallOnly {
		return cc.FirewallApply(&cfg)
	} else if dump {
		return config.Write(cfg, os.Stdout)
	} else if dumpJSON {
		return json.NewEncoder(os.Stdout).Encode(&cfg)
	}

	return cc.RunApply(&cfg)
}
