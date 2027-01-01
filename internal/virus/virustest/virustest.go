// Package virustest provides a stand-in for clamd in tests.
package virustest

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"testing"
)

// EICAR returns the standard anti-virus test file. It is put together at
// run time so that virus scanners don't remove the source code or tests.
func EICAR() string {
	return `X5O!P%@AP[4\PZX54(P^)7CC)7}$` + "EICAR-STANDARD-" + "ANTIVIRUS-TEST-FILE!$H+H*"
}

// Start runs a server that speaks the INSTREAM protocol of clamd and finds
// the EICAR test file. Like StreamMaxLength, maxLen limits the size of
// messages. It returns the address of the server.
func Start(t *testing.T, maxLen int) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				io.WriteString(conn, answer(bufio.NewReader(conn), maxLen)+"\x00")
			}()
		}
	}()
	return ln.Addr().String()
}

func answer(r *bufio.Reader, maxLen int) string {
	if cmd, err := r.ReadString(0); err != nil || cmd != "zINSTREAM\x00" {
		return "UNKNOWN COMMAND"
	}
	var data []byte
	for {
		var size uint32
		if err := binary.Read(r, binary.BigEndian, &size); err != nil {
			return "INSTREAM: read error. ERROR"
		}
		if size == 0 {
			break
		}
		if len(data)+int(size) > maxLen {
			return "INSTREAM size limit exceeded. ERROR"
		}
		chunk := make([]byte, size)
		if _, err := io.ReadFull(r, chunk); err != nil {
			return "INSTREAM: read error. ERROR"
		}
		data = append(data, chunk...)
	}
	if bytes.Contains(data, []byte(EICAR())) {
		return "stream: Eicar-Test-Signature FOUND"
	}
	return "stream: OK"
}
