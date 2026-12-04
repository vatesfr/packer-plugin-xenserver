package common

import (
	"io"
	"strings"
	"testing"
)

func TestReadResponseHead(t *testing.T) {
	// xapi's response and the VNC server's greeting, received in one read.
	r := strings.NewReader("HTTP/1.1 200 OK\r\nConnection: keep-alive\r\n\r\nRFB 003.008\n")

	head, err := readResponseHead(r)
	if err != nil {
		t.Fatalf("should not have error: %s", err)
	}
	if string(head) != "HTTP/1.1 200 OK\r\nConnection: keep-alive\r\n\r\n" {
		t.Errorf("bad head: %q", head)
	}

	rest, _ := io.ReadAll(r)
	if string(rest) != "RFB 003.008\n" {
		t.Errorf("the greeting must be left unread, got: %q", rest)
	}
}

func TestReadResponseHead_EOF(t *testing.T) {
	if _, err := readResponseHead(strings.NewReader("HTTP/1.1 200 OK\r\n")); err == nil {
		t.Fatal("should have error")
	}
}
