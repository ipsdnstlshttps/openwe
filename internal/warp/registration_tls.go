package warp

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
)

func registrationTransport() *http.Transport {
	dialer := &net.Dialer{}
	return &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			conn, err := dialer.DialContext(ctx, network, address)
			if err != nil {
				return nil, err
			}
			return &registrationTLSConn{Conn: conn}, nil
		},
	}
}

// Split the first ClientHello across two TLS records. The TLS handshake
// message itself stays identical, including the name used for verification.
type registrationTLSConn struct {
	net.Conn
	wrote bool
}

func (c *registrationTLSConn) Write(data []byte) (int, error) {
	first := !c.wrote
	c.wrote = true
	const headerSize, split = 5, 8
	if !first || len(data) <= headerSize+split || data[0] != 22 || data[headerSize] != 1 ||
		int(binary.BigEndian.Uint16(data[3:headerSize])) != len(data)-headerSize {
		return c.Conn.Write(data)
	}
	for _, body := range [][]byte{data[headerSize : headerSize+split], data[headerSize+split:]} {
		record := append([]byte(nil), data[:3]...)
		record = binary.BigEndian.AppendUint16(record, uint16(len(body)))
		record = append(record, body...)
		n, err := c.Conn.Write(record)
		if err != nil {
			return 0, err
		}
		if n != len(record) {
			return 0, io.ErrShortWrite
		}
	}
	return len(data), nil
}
