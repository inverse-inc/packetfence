package network

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"sync"
	"syscall"
	"time"

	"github.com/Sereal/Sereal/Go/sereal"
	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/manager"
)

const (
	retryOnAcceptFailure = 5
	waitOnAcceptFailure  = time.Millisecond * 5
)

type (
	NetConfig struct {
		Proto      string // tcp or unix
		Port       string // for tcp
		PerlPort   string // for tcp
		Host       string // for tcp
		Socket     string // for unix
		PerlSocket string // for unix
	}

	Server struct {
		logger   *slog.Logger
		Listener net.Listener
		NetConf  NetConfig
	}

	Client struct {
		serealEnc *sereal.Encoder
		c         net.Conn
	}
)

func NewServer(logger *slog.Logger, netconf NetConfig) *Server {
	var server Server
	server.logger = logger
	server.NetConf = netconf
	return &server
}

func (s *Server) Run(ctx context.Context, manager *manager.Manager) error {
	var err error
	s.logger.InfoContext(ctx, fmt.Sprintf("Starting server on %s socket...", s.NetConf.Proto))
	if s.NetConf.Proto == "tcp" {
		s.Listener, err = net.Listen("tcp", s.NetConf.Host+":"+s.NetConf.Port)
		if err != nil {
			s.logger.ErrorContext(ctx, err.Error())
			return err
		}
	} else {
		_ = os.Remove(s.NetConf.Socket)
		old := syscall.Umask(0o117)
		s.Listener, err = net.Listen("unix", s.NetConf.Socket)
		syscall.Umask(old)
		if err != nil {
			return err
		}
		if err := os.Chmod(s.NetConf.Socket, 0o660); err != nil {
			s.Listener.Close() //nolint:errcheck
			return err
		}
	}
	go func() { <-ctx.Done(); s.Listener.Close() }()
	s.logger.InfoContext(ctx, "... now listening on "+s.Listener.Addr().Network()+" socket "+s.Listener.Addr().String())
	if err := s.listenAndServe(ctx, manager); err != nil {
		if !errors.Is(err, net.ErrClosed) {
			s.logger.ErrorContext(ctx, "server stopped", "err", err.Error())
			return err
		}
	}
	return nil
}

func (s *Server) listenAndServe(ctx context.Context, m *manager.Manager) error {
	var wg sync.WaitGroup
	defer wg.Wait()
	retry := retryOnAcceptFailure
	for {
		c, err := s.Listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			default:
				retry -= 1
				time.Sleep(waitOnAcceptFailure)
			}
			if retry == 0 {
				return fmt.Errorf("%d failed Accept()", retryOnAcceptFailure)
			}
			continue
		}
		retry = retryOnAcceptFailure
		wg.Go(func() {
			defer c.Close() //nolint:errcheck
			serealEnc := sereal.NewEncoderV5()
			serealEnc.PerlCompat = true
			client := Client{c: c, serealEnc: serealEnc}
			if err := s.processRequests(ctx, m, &client); err != nil {
				s.logger.ErrorContext(ctx, "request", "addr", c.RemoteAddr(), "err", err.Error())
				return
			}
		})
	}
}

func (s *Server) processRequests(ctx context.Context, m *manager.Manager, client *Client) error {
	// read the request
	data, err := readJSON(client.c)
	if err != nil {
		s.logger.ErrorContext(ctx, "process", "err", err.Error())
		return err
	}
	// parse the request
	var request manager.Request
	if err = json.Unmarshal(data, &request); err != nil {
		s.logger.ErrorContext(ctx, err.Error())
		return err
	}
	response, err := m.Process(ctx, request)
	if err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			// Proxy the request to pfconfig Perl
			perlC, err2 := s.getPerlPfConfigConn()
			if err2 != nil {
				s.logger.ErrorContext(ctx, "cannot connect to Perl pfconfig", "err", err2.Error())
				return errors.Join(err, err2)
			}
			defer perlC.Close() //nolint:errcheck
			return proxyRequest(client.c, perlC, data)
		}
		// legacy perl still returns values on errors like {"element": nil}, and does not return the error
		// here, when the error comes from us, we close the connection to specify an unrecoverable error
		// => check the code and namespace definition
		if response == nil {
			s.logger.ErrorContext(ctx, "process", "err", err.Error())
			return err
		}
	}
	// also proxy the 'expire' method to Perl pfconfig
	if request.Method == "expire" {
		s.logger.InfoContext(ctx, "proxy 'expire' after pfconfig-go has treated it")
		// log but ignore errors here, we still need to send the response to client
		go func() { _ = s.processExpire(ctx, data) }()
	}
	return sendResponse(client, request.Encoding, response)
}

func (s *Server) processExpire(ctx context.Context, data []byte) error {
	perlC, err := s.getPerlPfConfigConn()
	if err != nil {
		s.logger.ErrorContext(ctx, "cannot connect to Perl pfconfig", "err", err.Error())
		return err
	}
	defer perlC.Close() //nolint:errcheck
	if err = sendData(perlC, data); err != nil {
		s.logger.ErrorContext(ctx, "proxy expire", "err", err)
		// continue to return the response to the caller, even if their is an issue in perl-pfconfig
	} else {
		if err = drainReadData(perlC); err != nil {
			s.logger.ErrorContext(ctx, "cannot drain 'expire' response from Perl pfconfig", "err", err)
			// ignore
		}
	}
	return nil
}

func sendResponse(client *Client, encoding string, response any) error {
	if encoding == "json" {
		return sendJSONData(client.c, response)
	} else {
		return sendSerealData(client.serealEnc, client.c, response)
	}
}

func (s *Server) getPerlPfConfigConn() (net.Conn, error) {
	switch s.NetConf.Proto {
	case "unix":
		return net.Dial("unix", s.NetConf.PerlSocket)
	case "tcp":
		return net.Dial("tcp", s.NetConf.Host+":"+s.NetConf.PerlPort)
	default:
		return nil, errors.ErrUnsupported
	}
}
