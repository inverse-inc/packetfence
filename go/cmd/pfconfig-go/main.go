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

type (
	CmdArgs struct {
		Proto    string // tcp or unix
		Port     string // for tcp
		PerlPort string // for tcp
		Host     string // for tcp
	}

	Pfconfig struct {
		Logger         *slog.Logger
		SerealEnc      *sereal.Encoder // Seareal encoder
		ServerListener net.Listener    // Listenner of the current server
		PerlConn       net.Conn        // Connection to Perl pfconfig
		Args           CmdArgs         // CLI args
	}
)

func run() error {
	slog.SetLogLoggerLevel(slog.LevelDebug)
	var err error
	var pfconfig Pfconfig
	ctx := context.Background()
	logger := slog.Default()
	pfconfig.Logger = logger
	ctx, cancel := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM, syscall.SIGQUIT, syscall.SIGABRT)
	defer cancel()
	logger.InfoContext(ctx, "Loading pfconfig.conf...")
	if err = processPfconfigConf(&pfconfig.Args); err != nil {
		logger.ErrorContext(ctx, err.Error())
		return err
	}
	if err = processArgs(&pfconfig.Args); err != nil {
		usage(err)
		return err
	}
	logger.InfoContext(ctx, "... done!")
	logger.InfoContext(ctx, "Preloading all configuration files...")
	memCache := cache.NewShardedCache[string, any](64, cache.HashString)
	pfconfig.SerealEnc = sereal.NewEncoderV5()
	pfconfig.SerealEnc.PerlCompat = true
	pfManager := manager.NewManager(logger, pfFolder, memCache)
	if err = pfManager.LoadConfigs(); err != nil {
		logger.ErrorContext(ctx, err.Error())
		return err
	}
	logger.InfoContext(ctx, "... done!")
	logger.InfoContext(ctx, "Connection to Perl pfconfig service...")
	if pfconfig.Args.Proto == "tcp" {
		pfconfig.PerlConn, err = net.Dial("tcp", pfconfig.Args.Host+":"+pfconfig.Args.PerlPort)
	} else {
		socketPath := filepath.Clean(filepath.Join(pfFolder, perlPfconfigSocketPath))
		pfconfig.PerlConn, err = net.Dial("unix", socketPath)
	}
	if err != nil {
		pfconfig.Logger.InfoContext(ctx, "dial pfconfig perl", "err", err.Error())
		return err
	}
	defer pfconfig.PerlConn.Close() //nolint:errcheck
	logger.InfoContext(ctx, "... done!")
	logger.InfoContext(ctx, fmt.Sprintf("Starting server on %s socket...", pfconfig.Args.Proto))
	if pfconfig.Args.Proto == "tcp" {
		pfconfig.ServerListener, err = net.Listen("tcp", pfconfig.Args.Host+":"+pfconfig.Args.Port)
	} else {
		socketPath := filepath.Clean(filepath.Join(pfFolder, goPfconfigSocketPath))
		pfconfig.ServerListener, err = net.Listen("unix", socketPath)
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
	go func() { <-ctx.Done(); pfconfig.ServerListener.Close() }()
	logger.InfoContext(ctx, "... now listening on "+pfconfig.ServerListener.Addr().Network()+" socket "+pfconfig.ServerListener.Addr().String())
	if err := runServer(ctx, &pfconfig, pfManager); err != nil {
		if !errors.Is(err, net.ErrClosed) {
			logger.ErrorContext(ctx, "server stopped", "err", err.Error())
		}
	}
	logger.InfoContext(ctx, "Server stopped!")
	return nil
}

func runServer(ctx context.Context, pfconfig *Pfconfig, m *manager.Manager) error {
	var wg sync.WaitGroup
	defer wg.Wait()
	retry := 5
	for {
		reqConn, err := pfconfig.ServerListener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
				retry -= 1
				time.Sleep(time.Millisecond * 3)
			}
			if retry == 0 {
				return errors.New("5 failed Accept()")
			}
			continue
		}
		retry = 5
		wg.Go(func() {
			defer reqConn.Close() //nolint:errcheck
			if err := manageRequest(ctx, pfconfig, m, reqConn); err != nil {
				pfconfig.Logger.ErrorContext(ctx, "request", "addr", reqConn.RemoteAddr(), "err", err.Error())
				return
			}
		})
	}
}

func manageRequest(ctx context.Context, pfconfig *Pfconfig, m *manager.Manager, c net.Conn) error {
	// read the request
	data, err := ReadJSON(c)
	if err != nil {
		pfconfig.Logger.ErrorContext(ctx, "process", "err", err.Error())
		return err
	}
	// parse the request
	var request manager.Request
	if err = json.Unmarshal(data, &request); err != nil {
		pfconfig.Logger.ErrorContext(ctx, err.Error())
		return err
	}
	// Treat the request in the new pfconfig
	response, err := m.Process(ctx, request)
	if err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			// Proxy the request to pfconfig Perl
			return proxyRequest(ctx, pfconfig, c, data)
		}
		// legacy perl still returns values on errors like {"element": nil}, and does not return the error
		// here, when the error comes from us, we close the connection to specify an unrecoverable error
		// => check the code and namespace definition
		if response == nil {
			pfconfig.Logger.ErrorContext(ctx, "process", "err", err.Error())
			return err
		}
	}
	if request.Method == "expire" {
		pfconfig.Logger.InfoContext(ctx, "proxy expire after pfconfig-go has treated it")
		if err = SendData(pfconfig.PerlConn, data); err != nil {
			pfconfig.Logger.ErrorContext(ctx, "proxy expire", "err", err)
			// continue to return the response to the caller, even if their is an issue in perl-pfconfig
		}
	}
	return sendResponse(pfconfig, c, request.Encoding, response)
}

func sendResponse(pfconfig *Pfconfig, c net.Conn, encoding string, response any) error {
	if encoding == "json" {
		return SendJSONData(c, response)
	} else {
		return SendSerealData(pfconfig, c, response)
	}
}

const maxRequestSize = 1 << 20 // 1 MiB

// ReadJSON reads exactly one JSON value (the request) from c and returns its raw bytes.
// It returns as soon as the value is complete, so it does not depend on the
// client closing or half-closing the connection. Set a deadline on c beforehand
// if a stalled client must not block forever.
func ReadJSON(c net.Conn) ([]byte, error) {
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

func SendData(c net.Conn, data []byte) error {
	c.SetWriteDeadline(time.Now().Add(time.Second * 5))
	_, err := c.Write(data)
	return err
}

func SendJSONData(c net.Conn, data any) error {
	tmp, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return SendData(c, tmp)
}

func SendSerealData(pfconfig *Pfconfig, c net.Conn, data any) error {
	content, err := pfconfig.SerealEnc.Marshal(data)
	if err != nil {
		return err
	}
	tmp := make([]byte, len(content)+4)
	binary.LittleEndian.PutUint32(tmp[:4], uint32(len(tmp)))
	copy(tmp[4:], content)
	return SendData(c, tmp)
}

func proxyRequest(ctx context.Context, pfconfig *Pfconfig, reqConn net.Conn, data []byte) error {
	var err error
	c := pfconfig.PerlConn
	if err = SendData(c, data); err != nil {
		pfconfig.Logger.ErrorContext(ctx, "proxyRequest send data", "err", err.Error())
		return err
	}
	// fast proxy
	reqConn.SetDeadline(time.Now().Add(time.Second * 5))
	c.SetDeadline(time.Now().Add(time.Second * 5))
	_, err = io.Copy(reqConn, c)
	if err != nil {
		pfconfig.Logger.ErrorContext(ctx, "proxy request from perl pfconfig to service", "err", err.Error())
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

func usage(err error) {
	fmt.Fprintf(os.Stderr, "error: %s\n", err.Error())
	flag.Usage()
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

func processArgs(cmdArgs *CmdArgs) error {
	proto := flag.String("proto", "unix", "Protocol for the socket")
	port := flag.String("port", "44444", "Port for TCP server")
	perlPort := flag.String("perl-port", "44441", "Port to Perl pfconfig service")
	host := flag.String("host", "127.0.0.1", "Host for TCP server")
	flag.Parse()
	if *proto != "unix" && *proto != "tcp" {
		return fmt.Errorf("invalid proto %s", *proto)
	}
	if isFlagPassed("host") || len(cmdArgs.Host) == 0 {
		cmdArgs.Host = *host
	}
	if isFlagPassed("port") || len(cmdArgs.Port) == 0 {
		cmdArgs.Port = *port
	}
	if isFlagPassed("perl-port") || len(cmdArgs.PerlPort) == 0 {
		cmdArgs.PerlPort = *perlPort
	}
	if isFlagPassed("proto") || len(cmdArgs.Proto) == 0 {
		cmdArgs.Proto = *proto
	}
	return nil
}

func processPfconfigConf(args *CmdArgs) error {
	pfconfigFilePath := filepath.Clean(filepath.Join(pfFolder, loader.ConfFilesDir, loader.PfconfigFilePath))
	pfconfig, err := loader.LoadConf(pfconfigFilePath)
	if err != nil {
		return err
	}
	pfconfigValues, ok := pfconfig.GetSection("general")
	if !ok {
		return errors.New("pfconfig.conf has no [general] section")
	}
	if v, ok := pfconfigValues["tcp_port"]; ok {
		args.Port = v
	}
	if v, ok := pfconfigValues["tcp_port_perl"]; ok {
		args.PerlPort = v
	}
	if v, ok := pfconfigValues["tcp_host"]; ok {
		args.Host = v
	}
	if v, ok := pfconfigValues["proto"]; ok {
		args.Proto = v
	}
	return nil
}
