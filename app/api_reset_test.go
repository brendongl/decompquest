package main

import (
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"testing"
	"time"
)

// A request whose body arrives while a button that ignores it is being handled must still end in a clean
// close. A reset makes Windows throw away the answer.
func TestUnreadRequestBodyDoesNotResetTheConnection(t *testing.T) {
	isolateShift(t)
	srv := httptest.NewServer(newMux())
	defer srv.Close()
	addr := srv.Listener.Addr().String()
	for i := 0; i < 60; i++ {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		fmt.Fprintf(c, "POST /api/setup/finish HTTP/1.1\r\nHost: %s\r\nX-SC: 1\r\nContent-Length: 2\r\nConnection: close\r\n\r\n", addr)
		time.Sleep(time.Duration(i%6) * 200 * time.Microsecond)
		_, _ = io.WriteString(c, "{}")
		b, err := io.ReadAll(c)
		c.Close()
		if err != nil || len(b) == 0 {
			t.Fatalf("try %d: the answer was cut off: %v %q", i, err, b)
		}
	}
}
