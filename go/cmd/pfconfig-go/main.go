package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/cache"
	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/loader"
	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/manager"
	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/network"
)

const (
	pfFolder               = "/usr/local/pf/"
	goPfconfigSocketPath   = "var/run/pfconfig-go.sock"
	perlPfconfigSocketPath = "var/run/pfconfig.sock"
)

type (
	Pfconfig struct {
		Logger    *slog.Logger
		NetConfig network.NetConfig
	}
)

func run() error {
	var err error
	slog.SetLogLoggerLevel(slog.LevelDebug)
	logger := slog.Default()
	ctx := context.Background()

	logger.InfoContext(ctx, "Loading pfconfig.conf and CLI args...")
	pfconfig, err := loadPfconf()
	if err != nil {
		logger.ErrorContext(ctx, "cannot load pfconfig and CLI args", "err", err.Error())
		return err
	}
	pfconfig.Logger = logger
	logger.InfoContext(ctx, "... done!")

	logger.InfoContext(ctx, "Preloading all configuration files...")
	memCache := cache.NewShardedCache[string, any](64, cache.HashString)
	pfManager := manager.NewManager(logger, pfFolder, memCache)
	if err = pfManager.LoadConfigs(); err != nil {
		logger.ErrorContext(ctx, "cannot preload configuration files", "err", err.Error())
		return err
	}
	logger.InfoContext(ctx, "... done!")

	// Gracefull shutdown
	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGABRT)
	defer cancel()

	server := network.NewServer(logger, pfconfig.NetConfig)
	if err := server.Run(ctx, pfManager); err != nil {
		logger.ErrorContext(ctx, err.Error())
		return err
	}
	logger.InfoContext(ctx, "Server gracefully stopped!")
	return nil
}

func isFlagPassed(name string) bool {
	found := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}

// processArgs reads args from CLI and erase any args provided
func processArgs(pfconfig *Pfconfig) error {
	proto := flag.String("proto", "unix", "Protocol for the server socket")
	port := flag.String("port", "44444", "Port for TCP server")
	perlPort := flag.String("perl-port", "44441", "Port to TCP Perl pfconfig server")
	host := flag.String("host", "127.0.0.1", "Host for TCP server")
	socket := flag.String("socket", goPfconfigSocketPath, "Socket for unix server")
	perlSocket := flag.String("perl-socket", perlPfconfigSocketPath, "Socket for unix Perl server")
	flag.Parse()
	if *proto != "unix" && *proto != "tcp" {
		return fmt.Errorf("invalid proto %s", *proto)
	}
	if isFlagPassed("host") || len(pfconfig.NetConfig.Host) == 0 {
		pfconfig.NetConfig.Host = *host
	}
	if isFlagPassed("port") || len(pfconfig.NetConfig.Port) == 0 {
		pfconfig.NetConfig.Port = *port
	}
	if isFlagPassed("perl-port") || len(pfconfig.NetConfig.PerlPort) == 0 {
		pfconfig.NetConfig.PerlPort = *perlPort
	}
	if isFlagPassed("proto") || len(pfconfig.NetConfig.Proto) == 0 {
		pfconfig.NetConfig.Proto = *proto
	}
	if isFlagPassed("socket") || len(pfconfig.NetConfig.Socket) == 0 {
		pfconfig.NetConfig.Socket = *socket
	}
	if isFlagPassed("perl-socket") || len(pfconfig.NetConfig.PerlSocket) == 0 {
		pfconfig.NetConfig.PerlSocket = *perlSocket
	}

	if pfconfig.NetConfig.Socket[0] != '/' {
		pfconfig.NetConfig.Socket = filepath.Join(pfFolder, pfconfig.NetConfig.Socket)
	}
	if pfconfig.NetConfig.PerlSocket[0] != '/' {
		pfconfig.NetConfig.PerlSocket = filepath.Join(pfFolder, pfconfig.NetConfig.PerlSocket)
	}
	pfconfig.NetConfig.Socket = filepath.Clean(pfconfig.NetConfig.Socket)
	pfconfig.NetConfig.PerlSocket = filepath.Clean(pfconfig.NetConfig.PerlSocket)
	return nil
}

// processPfconfig set args from pfconfig.conf
func processPfconfig(pfconfig *Pfconfig) error {
	pfconfigFilePath := filepath.Clean(filepath.Join(pfFolder, loader.ConfFilesDir, loader.PfconfigFilePath))
	config, err := loader.LoadConf(pfconfigFilePath)
	if err != nil {
		return err
	}
	pfconfigValues, ok := config.GetSection("general")
	if !ok {
		return errors.New("pfconfig.conf has no [general] section")
	}
	if v, ok := pfconfigValues["tcp_port"]; ok {
		pfconfig.NetConfig.Port = v
	}
	if v, ok := pfconfigValues["tcp_port_perl"]; ok {
		pfconfig.NetConfig.PerlPort = v
	}
	if v, ok := pfconfigValues["tcp_host"]; ok {
		pfconfig.NetConfig.Host = v
	}
	if v, ok := pfconfigValues["proto"]; ok {
		pfconfig.NetConfig.Proto = v
	}
	return nil
}

func loadPfconf() (*Pfconfig, error) {
	var pfconfig Pfconfig
	// first load pfconfig.conf
	if err := processPfconfig(&pfconfig); err != nil {
		return nil, err
	}
	// then erase any args from CLI => usefull for dev/testing, not used in prod
	if err := processArgs(&pfconfig); err != nil {
		flag.Usage()
		return nil, err
	}
	return &pfconfig, nil
}

func main() {
	if err := run(); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}
