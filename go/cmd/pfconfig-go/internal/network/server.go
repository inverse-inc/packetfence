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
	"github.com/coreos/go-systemd/daemon"
	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/manager"
	"github.com/inverse-inc/packetfence/go/cmd/pfconfig-go/internal/namespace"
)

const (
	retryOnAcceptFailure = 6
	waitOnAcceptFailure  = time.Millisecond * 500
	socketTimeout        = time.Second * 5
	perlSocketTimeout    = time.Second * 2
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
		s.Listener, err = net.Listen("tcp", "0.0.0.0:"+s.NetConf.Port)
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
		if err = os.Chmod(s.NetConf.Socket, 0o660); err != nil {
			s.Listener.Close() //nolint:errcheck
			return err
		}
	}
	go func() { <-ctx.Done(); s.Listener.Close() }() //nolint:errcheck
	// DO NOT START if pfconfig Perl is not up and running
	//if c, err := s.connectToPfconfigPerl(ctx, perlStartupSocketTimeout); err != nil {
	//	if ctx.Err() != nil {
	//		return nil
	//	} else {
	//		s.logger.ErrorContext(ctx, err.Error())
	//		return err
	//	}
	//} else {
	//	_ = c.Close()
	//}
	s.logger.InfoContext(ctx, "... now listening on "+s.Listener.Addr().Network()+" socket "+s.Listener.Addr().String())
	_, _ = daemon.SdNotify(false, "READY=1")
	defer daemon.SdNotify(false, "STOPPING=1") //nolint:errcheck
	go func() {
		var inter time.Duration
		if inter, err = daemon.SdWatchdogEnabled(false); err != nil || inter == 0 {
			return
		}
		for {
			_, _ = daemon.SdNotify(false, "WATCHDOG=1")
			select {
			case <-ctx.Done():
				return
			case <-time.After(inter / 2):
			}
		}
	}()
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
			client := Client{c: c}
			if err := s.processRequest(ctx, m, &client); err != nil {
				s.logger.ErrorContext(ctx, "request", "addr", c.RemoteAddr(), "err", err.Error())
				return
			}
		})
	}
}

func (s *Server) processRequest(ctx context.Context, m *manager.Manager, client *Client) error {
	// read the request
	data, err := readJSON(client.c)
	if err != nil {
		return err
	}
	// parse the request
	var request manager.Request
	if err = json.Unmarshal(data, &request); err != nil {
		s.logger.ErrorContext(ctx, "invalid json request", "err", err.Error())
		return sendResponse(m, client, request, nil)
	}
	response, err := m.Process(ctx, request)
	if err != nil {
		if errors.Is(err, errors.ErrUnsupported) {
			// Proxy the request to pfconfig Perl
			perlC, err2 := s.connectToPfconfigPerl(ctx, perlSocketTimeout)
			if err2 != nil {
				s.logger.ErrorContext(ctx, "processRequests", "err", err.Error())
				s.logger.ErrorContext(ctx, "cannot connect to Perl pfconfig", "err", err2.Error())
				return sendResponse(m, client, request, nil)
			}
			defer perlC.Close()       //nolint:errcheck
			data = append(data, '\n') // put the NL back for Perl compat
			if err = proxyRequest(client.c, perlC, data); err == nil {
				if request.Method == "expire" || request.Method == "pull_expire" {
					m.UpdateLastTouchCache()
				}
			}
			return err
		}
		if namespace.IsErrorFromNamespace(err) || errors.Is(err, manager.ErrInvalidQuery) || errors.Is(err, manager.ErrNotInCache) { // perl compat
			s.logger.ErrorContext(ctx, "processRequests", "err", err.Error())
			return sendResponse(m, client, request, nil)
		}
		if errors.Is(err, manager.ErrMethodNotSupported) { // perl compat
			response = nil
		}
		// log any other error and continue with the reply
		// s.logger.InfoContext(ctx, "non fatal error during query process", "err", err.Error())
	}
	// also proxy the 'expire' method to Perl pfconfig
	if request.Method == "expire" {
		s.logger.InfoContext(ctx, "proxy 'expire' after pfconfig-go has treated it")
		// log but ignore errors here, we still need to send the response to client
		data = append(data, '\n') // put the NL back for Perl compat
		_ = s.processExpire(ctx, data)
		m.UpdateLastTouchCache()
	}
	return sendResponse(m, client, request, response)
}

func (s *Server) processExpire(ctx context.Context, data []byte) error {
	perlC, err := s.connectToPfconfigPerl(ctx, perlSocketTimeout)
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

func sendResponse(m *manager.Manager, client *Client, request manager.Request, response map[string]any) error {
	switch request.Encoding {
	case "json":
		if response == nil {
			response = make(map[string]any, 2)
			response["error"] = "No valid element was found for query"
		}
		if !request.NoLastTouchCache {
			response["last_touch_cache"] = m.LastTouchCache()
		}
		if err := sendJSONData(client.c, response); err != nil {
			if errors.Is(err, errJSONMarshal) {
				errs := err.(interface{ Unwrap() []error }).Unwrap()
				data := make(map[string]any, 1)
				data["error"] = fmt.Sprintf("Cannot transform object into JSON data: %s", errs[1].Error())
				return sendJSONData(client.c, data)
			} else {
				return err
			}
		}
	default:
		if !request.NoLastTouchCache {
			if response == nil {
				response = make(map[string]any, 1)
			}
			response["last_touch_cache"] = m.LastTouchCache()
		}
		return sendSerealData(client.c, response)
	}
	return nil
}

// connectToPfconfigPerl try to connect to pfconfig Perl service
func (s *Server) connectToPfconfigPerl(ctx context.Context, timeout time.Duration) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var err error
	var d net.Dialer
	var c net.Conn
	for {
		if c, err = d.DialContext(ctx, "unix", s.NetConf.PerlSocket); err == nil {
			return c, nil
		}
		select {
		case <-ctx.Done():
			return nil, errors.Join(errors.New("connection to pfconfig perl timeout"), err)
		case <-time.After(time.Second * 1):
		}
	}
}
