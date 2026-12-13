package config

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestOutboundTransportSOCKS5(t *testing.T) {
	for _, scheme := range []string{"socks5", "socks5h"} {
		t.Run(scheme, func(t *testing.T) {
			t.Setenv("NO_PROXY", "")
			t.Setenv("no_proxy", "")
			ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			if err := ln.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			serverErr := make(chan error, 1)
			go func() { serverErr <- serveTestSOCKS5(ln) }()
			tr := NewOutboundTransport(func() string { return scheme + "://" + ln.Addr().String() }, 5*time.Second)
			defer tr.CloseIdleConnections()
			client := &http.Client{Transport: tr, Timeout: 5 * time.Second}
			resp, err := client.Get("http://upstream.example.invalid/resource")
			if err != nil {
				ln.Close()
				t.Fatalf("SOCKS request: %v (test proxy: %v)", err, <-serverErr)
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil || resp.StatusCode != http.StatusOK || string(body) != "ok" {
				t.Errorf("unexpected response: status=%d body=%q err=%v", resp.StatusCode, body, err)
			}
			if err := <-serverErr; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func serveTestSOCKS5(ln *net.TCPListener) error {
	conn, err := ln.Accept()
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := conn.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return err
	}
	r := bufio.NewReader(conn)
	check := func(want []byte) error {
		got := make([]byte, len(want))
		if _, err := io.ReadFull(r, got); err != nil {
			return err
		}
		if !bytes.Equal(got, want) {
			return fmt.Errorf("SOCKS handshake: got %x, want %x", got, want)
		}
		return nil
	}
	if err := check([]byte{5, 1, 0}); err != nil {
		return err
	}
	if _, err := conn.Write([]byte{5, 0}); err != nil {
		return err
	}
	const host = "upstream.example.invalid"
	request := append([]byte{5, 1, 0, 3, byte(len(host))}, host...)
	if err := check(append(request, 0, 80)); err != nil {
		return err
	}
	if _, err := conn.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80}); err != nil {
		return err
	}
	req, err := http.ReadRequest(r)
	if err != nil {
		return err
	}
	defer req.Body.Close()
	if req.Host != host || req.URL.RequestURI() != "/resource" {
		return fmt.Errorf("unexpected tunneled request: %s %s", req.Host, req.URL)
	}
	_, err = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\nConnection: close\r\n\r\nok")
	return err
}
