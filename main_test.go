package main

import (
	"context"
	"io"
	"net"
	"testing"
	"time"
)

func startEchoSFTPStub(t *testing.T) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen stub: %v", err)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				// Simulate SSH/SFTP server sending banner first.
				_, _ = conn.Write([]byte("SSH-2.0-StubSFTP\r\n"))
				_, _ = io.Copy(conn, conn)
			}(c)
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close() }
}

func TestDirectProxy(t *testing.T) {
	stubAddr, stopStub := startEchoSFTPStub(t)
	defer stopStub()

	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("probe port: %v", err)
	}
	_, port, _ := net.SplitHostPort(probe.Addr().String())
	_ = probe.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cfg := defaultConfig()
	cfg.Mode = "proxy"
	cfg.ListenHost = "127.0.0.1"
	cfg.ListenPort = port
	cfg.TargetAddr = stubAddr
	go runDirectProxy(ctx, cfg)

	proxyAddr := net.JoinHostPort("127.0.0.1", port)
	var conn net.Conn
	for range 20 {
		conn, err = net.DialTimeout("tcp", proxyAddr, time.Second)
		if err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("dial proxy: %v", err)
	}
	defer conn.Close()

	buf := make([]byte, 32)
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("read banner: %v", err)
	}
	if string(buf[:n]) != "SSH-2.0-StubSFTP\r\n" {
		t.Fatalf("unexpected banner: %q", string(buf[:n]))
	}
}

func TestRelayAndAgent(t *testing.T) {
	stubAddr, stopStub := startEchoSFTPStub(t)
	defer stopStub()

	probe, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("probe port: %v", err)
	}
	_, port, _ := net.SplitHostPort(probe.Addr().String())
	_ = probe.Close()
	relayAddr := net.JoinHostPort("127.0.0.1", port)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	relayCfg := defaultConfig()
	relayCfg.Mode = "relay"
	relayCfg.ListenHost = "127.0.0.1"
	relayCfg.ListenPort = port
	relayCfg.TunnelToken = "secret-test-token"
	go runRelayServer(ctx, relayCfg)

	time.Sleep(100 * time.Millisecond)

	agentCfg := defaultConfig()
	agentCfg.Mode = "agent"
	agentCfg.RelayAddr = relayAddr
	agentCfg.LocalTarget = stubAddr
	agentCfg.TunnelToken = "secret-test-token"
	go runAgent(ctx, agentCfg)

	// Wait for agent to connect, then dial as SFTP client.
	time.Sleep(250 * time.Millisecond)
	conn, err := net.DialTimeout("tcp", relayAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial relay: %v", err)
	}
	defer conn.Close()

	buf := make([]byte, 32)
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, err := conn.Read(buf)
	if err != nil {
		t.Fatalf("read banner via tunnel: %v", err)
	}
	if string(buf[:n]) != "SSH-2.0-StubSFTP\r\n" {
		t.Fatalf("unexpected banner via tunnel: %q", string(buf[:n]))
	}
}
