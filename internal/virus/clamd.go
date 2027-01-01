// Package virus scans messages with a ClamAV daemon.
package virus

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

const (
	scanTimeout = 2 * time.Minute
	chunkSize   = 64 << 10
)

// Clamd is a client of a clamd server. ClamAV unpacks MIME messages and
// archives itself, so whole messages are sent.
type Clamd struct {
	network, addr string
}

// NewClamd returns a client for "unix:/path/to/socket" or "host:port".
func NewClamd(addr string) (*Clamd, error) {
	if p, ok := strings.CutPrefix(addr, "unix:"); ok {
		if p == "" {
			return nil, errors.New("the socket path is missing")
		}
		return &Clamd{"unix", p}, nil
	}
	if _, _, err := net.SplitHostPort(addr); err != nil {
		return nil, fmt.Errorf("must be unix:/path or host:port: %w", err)
	}
	return &Clamd{"tcp", addr}, nil
}

// Scan returns the name of the malware found in data, or "" if it is clean.
func (c *Clamd) Scan(ctx context.Context, data []byte) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, scanTimeout)
	defer cancel()
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, c.network, c.addr)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	deadline, _ := ctx.Deadline()
	conn.SetDeadline(deadline)
	defer context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })()

	// clamd may answer and close before reading everything, for example if
	// the message is too large, so look for an answer after a failed write.
	writeErr := send(conn, data)
	reply, err := bufio.NewReader(io.LimitReader(conn, 4096)).ReadString(0)
	if err != nil {
		if reply == "" && writeErr != nil {
			return "", writeErr
		}
		return "", fmt.Errorf("reading the answer of clamd: %w", err)
	}
	return parseReply(strings.TrimRight(reply, "\x00\n"))
}

func send(w io.Writer, data []byte) error {
	bw := bufio.NewWriterSize(w, chunkSize+4)
	bw.WriteString("zINSTREAM\x00")
	var size [4]byte
	for len(data) > 0 {
		n := min(len(data), chunkSize)
		binary.BigEndian.PutUint32(size[:], uint32(n))
		bw.Write(size[:])
		bw.Write(data[:n])
		data = data[n:]
	}
	bw.Write([]byte{0, 0, 0, 0})
	return bw.Flush()
}

func parseReply(s string) (string, error) {
	result := strings.TrimPrefix(s, "stream: ")
	if result == "OK" {
		return "", nil
	}
	if name, ok := strings.CutSuffix(result, " FOUND"); ok && name != "" {
		return name, nil
	}
	return "", fmt.Errorf("clamd: %s", s)
}
