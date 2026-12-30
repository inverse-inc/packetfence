package network

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"time"

	"github.com/Sereal/Sereal/Go/sereal"
)

const maxRequestSize = 1 << 20 // 1 MiB

var errJSONMarshal = errors.New("json marshall")

// ReadJSON reads exactly one JSON value (the request) from c and returns its raw bytes.
// It returns as soon as the value is complete, so it does not depend on the
// client closing or half-closing the connection.
func readJSON(c net.Conn) ([]byte, error) {
	_ = c.SetReadDeadline(time.Now().Add(socketTimeout))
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

func drainReadData(c net.Conn) error {
	_ = c.SetReadDeadline(time.Now().Add(socketTimeout))
	_, err := io.Copy(io.Discard, c)
	return err
}

func sendData(c net.Conn, data []byte) error {
	_ = c.SetWriteDeadline(time.Now().Add(socketTimeout))
	_, err := c.Write(data)
	return err
}

func sendJSONData(c net.Conn, data any) error {
	content, err := json.Marshal(data)
	if err != nil {
		return errors.Join(errJSONMarshal, err)
	}
	tmp := make([]byte, len(content)+4)
	binary.LittleEndian.PutUint32(tmp[:4], uint32(len(content)))
	copy(tmp[4:], content) // better copy than 2 syscall?
	return sendData(c, tmp)
}

func sendSerealData(c net.Conn, data any) error {
	// one enc per connection, one send per connection, so it's ok to create the encoder here
	enc := sereal.NewEncoderV5()
	enc.PerlCompat = true
	content, err := enc.Marshal(data)
	if err != nil {
		return err
	}
	tmp := make([]byte, len(content)+4)
	binary.LittleEndian.PutUint32(tmp[:4], uint32(len(content)))
	copy(tmp[4:], content) // better copy than 2 syscall?
	return sendData(c, tmp)
}

// ProxyRequest send a request to [toC] and forward the answer to [fromC]
func proxyRequest(fromC, toC net.Conn, data []byte) error {
	var err error
	if err = sendData(toC, data); err != nil {
		return err
	}
	// fast proxy
	_ = toC.SetReadDeadline(time.Now().Add(socketTimeout))
	_ = fromC.SetWriteDeadline(time.Now().Add(socketTimeout))
	_, err = io.Copy(fromC, toC)
	return err
}
