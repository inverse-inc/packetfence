package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"sync"
	"syscall"
	"time"

	"github.com/Sereal/Sereal/Go/sereal"
	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/cache"
	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/loader"
	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/manager"
)

const (
	pfFolder               = "/usr/local/pf/"
	goPfconfigSocketPath   = "var/run/pfconfig-go.sock"
	perlPfconfigSocketPath = "var/run/pfconfig.sock"
)

type CmdArgs struct {
	Proto string // tcp or unix
	Port  string // for tcp
	Host  string // for tcp
}

var serealEnc *sereal.Encoder

func isFlagPassed(name string) bool {
	found := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}

func processArgs(cmdArgs *CmdArgs) error {
	proto := flag.String("proto", "unix", "Protocol for the socket")
	port := flag.String("port", "44444", "Port for TCP server")
	host := flag.String("host", "127.0.0.1", "Host for TCP server")
	flag.Parse()
	if *proto != "unix" && *proto != "tcp" {
		return fmt.Errorf("invalid proto %s", *proto)
	}
	if isFlagPassed("host") {
		cmdArgs.Host = *host
	}
	if isFlagPassed("port") {
		cmdArgs.Port = *port
	}
	if isFlagPassed("proto") {
		cmdArgs.Proto = *proto
	}
	return nil
}

func usage(err error) {
	fmt.Fprintf(os.Stderr, "error: %s\n", err.Error())
	flag.Usage()
}

func processPfconfigConf(args *CmdArgs) error {
	pfconfigFilePath := filepath.Clean(filepath.Join(pfFolder, loader.ConfFilesDir, loader.PfconfigFilePath))
	pfconfig, err := loader.LoadConf(pfconfigFilePath)
	if err != nil {
		return err
	}
	pfconfigValues, ok := pfconfig.GetSection("general")
	if !ok {
		return errors.New("pfconfig.conf has not [general] section")
	}
	if v, ok := pfconfigValues["tcp_port"]; ok {
		args.Port = v
	}
	if v, ok := pfconfigValues["tcp_host"]; ok {
		args.Host = v
	}
	if v, ok := pfconfigValues["proto"]; ok {
		args.Proto = v
	}
	return nil
}

func run() error {
	var err error
	ctx := context.Background()
	logger := slog.Default()
	slog.SetLogLoggerLevel(slog.LevelDebug)
	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGABRT)
	defer cancel()
	memCache := cache.NewShardedCache[string, any](64, cache.HashString)
	serealEnc = sereal.NewEncoderV5()
	serealEnc.PerlCompat = true
	defer memCache.Close()
	logger.InfoContext(ctx, "Loading pfconfig.conf...")
	var cmdArgs CmdArgs
	if err = processPfconfigConf(&cmdArgs); err != nil {
		logger.ErrorContext(ctx, err.Error())
		return err
	}
	if err = processArgs(&cmdArgs); err != nil {
		usage(err)
		return err
	}
	logger.InfoContext(ctx, "... done!")
	logger.InfoContext(ctx, "Preloading all configuration files...")
	memCache.Reset()
	pfManager := manager.NewManager(logger, pfFolder, memCache)
	if err = pfManager.LoadConfigs(ctx); err != nil {
		logger.ErrorContext(ctx, err.Error())
		return err
	}
	logger.InfoContext(ctx, "... done!")
	logger.InfoContext(ctx, fmt.Sprintf("Starting server on %s socket...", cmdArgs.Proto))
	var l net.Listener
	if cmdArgs.Proto == "tcp" {
		l, err = net.Listen("tcp", cmdArgs.Host+":"+cmdArgs.Port)
	} else {
		socketPath := filepath.Clean(filepath.Join(pfFolder, goPfconfigSocketPath))
		l, err = net.Listen("unix", socketPath)
		if err != nil {
			_ = os.Remove(socketPath)
			logger.ErrorContext(ctx, "cannot listen on unix socket", "err", err.Error())
			return err
		}
		_ = os.Chmod(socketPath, 0o660)
	}
	if err != nil {
		logger.ErrorContext(ctx, err.Error())
		return err
	}
	go func() { <-ctx.Done(); l.Close() }()
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := runServer(ctx, logger, l, pfManager); err != nil {
			if !errors.Is(err, net.ErrClosed) {
				logger.ErrorContext(ctx, "server stopped", "err", err.Error())
			}
		}
	})
	logger.InfoContext(ctx, "... now listening on "+l.Addr().Network()+" socket "+l.Addr().String())
	wg.Wait()
	logger.InfoContext(ctx, "Server stopped!")
	return nil
}

func runServer(ctx context.Context, logger *slog.Logger, l net.Listener, m *manager.Manager) error {
	var wg sync.WaitGroup
	defer wg.Wait()
	for {
		reqConn, err := l.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			continue
		}
		//logger.InfoContext(ctx, "new connection")
		wg.Go(func() {
			defer reqConn.Close() //nolint:errcheck
			if err := manageRequest(ctx, logger, reqConn, m); err != nil {
				logger.ErrorContext(ctx, "request", "addr", reqConn.RemoteAddr(), "err", err.Error())
				return
			}
		})
	}
}

func manageRequest(ctx context.Context, logger *slog.Logger, c net.Conn, m *manager.Manager) error {
	// read the request
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	data, err := ReadRequest(c)
	if err != nil {
		logger.ErrorContext(ctx, "process", "err", err.Error())
		return sendError(c, "")
	}
	// parse the request
	var request manager.Request
	if err = json.Unmarshal(data, &request); err != nil {
		logger.ErrorContext(ctx, err.Error())
		return sendError(c, "")
	}
	// Treat the request in the new pfconfig
	response, err := m.Process(ctx, request)
	if err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			// Proxy the request to pfconfig Perl
			logger.InfoContext(ctx, "proxy", "req", request.Key)
			return proxyRequest(ctx, logger, c, data)
		}
		logger.ErrorContext(ctx, "process", "err", err.Error())
		return sendError(c, request.Encoding)
	}
	return sendResponse(c, request.Encoding, response)
}

func sendError(c net.Conn, encoding string) error {
	var err error
	c.SetWriteDeadline(time.Now().Add(time.Second * 5))
	if encoding == "json" {
		_, err = c.Write([]byte{'{', '}'})
	} else {
		_, err = c.Write([]byte{'\n'})
	}
	return err
}

func sendResponse(c net.Conn, encoding string, response any) error {
	if encoding == "json" {
		data, err := json.Marshal(response)
		if err != nil {
			return err
		}
		c.SetWriteDeadline(time.Now().Add(time.Second * 5))
		if _, err := c.Write(data); err != nil {
			return err
		}
	} else {
		jr, err := serealEnc.Marshal(response)
		if err != nil {
			return err
		}
		var header [4]byte
		binary.LittleEndian.PutUint32(header[:], uint32(len(jr)))
		c.SetWriteDeadline(time.Now().Add(time.Second * 5))
		if _, err := c.Write(header[:]); err != nil {
			return err
		}
		c.SetWriteDeadline(time.Now().Add(time.Second * 5))
		if _, err := c.Write(jr); err != nil {
			return err
		}
	}
	return nil
}

const maxRequestSize = 1 << 20 // 1 MiB

// ReadRequest reads exactly one JSON value (the request) from c and returns its raw bytes.
// It returns as soon as the value is complete, so it does not depend on the
// client closing or half-closing the connection. Set a deadline on c beforehand
// if a stalled client must not block forever.
func ReadRequest(c net.Conn) ([]byte, error) {
	c.SetReadDeadline(time.Now().Add(time.Second * 5))
	dec := json.NewDecoder(io.LimitReader(c, maxRequestSize))
	var raw json.RawMessage
	if err := dec.Decode(&raw); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, io.ErrUnexpectedEOF // closed before a full request
		}
		return nil, err
	}
	return raw, nil
}

func proxyRequest(ctx context.Context, logger *slog.Logger, reqConn net.Conn, data []byte) error {
	socketPath := filepath.Clean(filepath.Join(pfFolder, perlPfconfigSocketPath))
	c, err := net.Dial("unix", socketPath)
	if err != nil {
		logger.InfoContext(ctx, "dial", "err", err.Error())
		return err
	}
	defer c.Close() //nolint:errcheck
	c.SetWriteDeadline(time.Now().Add(time.Second * 5))
	_, err = c.Write(data)
	if err != nil {
		logger.ErrorContext(ctx, "proxy request to perl pfconfig", "err", err.Error())
		return err
	}
	// fast proxy
	reqConn.SetDeadline(time.Now().Add(time.Second * 6))
	_, err = io.Copy(reqConn, c)
	if err != nil {
		logger.ErrorContext(ctx, "proxy request from perl pfconfig to service", "err", err.Error())
		return err
	}
	return nil
}

func main() {
	if err := run(); err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}
