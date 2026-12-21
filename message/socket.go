package message

import (
	"context"
	"encoding/json"
	"net"
	"time"
)

// dial opens a session's socket. Every read and write on it ends after a while
// or with ctx, because a session that stops reading would hold a large message
// forever.
func dial(ctx context.Context, address string) (conn net.Conn, hangUp func(), err error) {
	conn, err = (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "unix", address)
	if err != nil {
		return nil, nil, err
	}
	conn.SetDeadline(time.Now().Add(10 * time.Second))
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Now()) })
	return conn, func() { stop(); conn.Close() }, nil
}

// writeLine sends a value as one line. sent reports whether any of it left,
// after which the session may have it.
func writeLine(conn net.Conn, value any) (sent bool, err error) {
	line, err := json.Marshal(value)
	if err != nil {
		return false, err
	}
	n, err := conn.Write(append(line, '\n'))
	return n > 0, err
}
