package proxy

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"strconv"
	"time"
)

func serveSOCKS(ctx context.Context, client net.Conn, dial dialFunc) {
	defer client.Close()
	stop := context.AfterFunc(ctx, func() { client.Close() })
	defer stop()
	client.SetDeadline(time.Now().Add(handshakeTimeout))

	var header [4]byte
	if _, err := io.ReadFull(client, header[:2]); err != nil || header[0] != 5 {
		return
	}
	methods := make([]byte, header[1])
	if _, err := io.ReadFull(client, methods); err != nil {
		return
	}
	if bytes.IndexByte(methods, 0) < 0 {
		client.Write([]byte{5, 0xff})
		return
	}
	if _, err := client.Write([]byte{5, 0}); err != nil {
		return
	}
	if _, err := io.ReadFull(client, header[:]); err != nil || header[0] != 5 || header[2] != 0 {
		return
	}
	reply := func(code byte) error {
		_, err := client.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
		return err
	}
	if header[1] != 1 {
		reply(7) // CONNECT only
		return
	}
	var size int
	switch header[3] {
	case 1:
		size = net.IPv4len
	case 4:
		size = net.IPv6len
	case 3:
		if _, err := io.ReadFull(client, header[:1]); err != nil || header[0] == 0 {
			reply(8)
			return
		}
		size = int(header[0])
	default:
		reply(8)
		return
	}
	addr := make([]byte, size+2)
	if _, err := io.ReadFull(client, addr); err != nil {
		return
	}
	port := binary.BigEndian.Uint16(addr[size:])
	if port == 0 {
		reply(1)
		return
	}
	host := string(addr[:size])
	if header[3] != 3 {
		host = net.IP(addr[:size]).String()
	}
	dst, err := dial(ctx, "tcp", net.JoinHostPort(host, strconv.Itoa(int(port))))
	if err != nil {
		reply(4)
		return
	}
	defer dst.Close()
	bound, ok := dst.LocalAddr().(*net.TCPAddr)
	if !ok {
		reply(1)
		return
	}
	ip, kind := bound.IP.To4(), byte(1)
	if ip == nil {
		ip, kind = bound.IP.To16(), 4
	}
	success := append([]byte{5, 0, 0, kind}, ip...)
	if _, err := client.Write(binary.BigEndian.AppendUint16(success, uint16(bound.Port))); err != nil {
		return
	}
	client.SetDeadline(time.Time{})
	relay(ctx, client, client, dst)
}
