package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	ctrlPrefix = "GO-PROXY-CTRL "
	dataPrefix = "GO-PROXY-DATA "
)

// Config lưu cấu hình chạy từ config.json, biến môi trường và tham số dòng lệnh.
type Config struct {
	Mode           string `json:"mode"`             // "relay", "agent", hoặc "proxy"
	ListenHost     string `json:"listen_host"`      // Địa chỉ lắng nghe (mặc định 0.0.0.0)
	ListenPort     string `json:"listen_port"`      // Cổng lắng nghe (tự lấy SERVER_PORT / PORT)
	TargetAddr     string `json:"target_addr"`      // Địa chỉ SFTP đích cho chế độ "proxy"
	RelayAddr      string `json:"relay_addr"`       // Địa chỉ relay công khai cho chế độ "agent"
	LocalTarget    string `json:"local_target"`     // Địa chỉ SFTP nội bộ cho chế độ "agent"
	TunnelToken    string `json:"tunnel_token"`     // Mã xác thực chung giữa "relay" và "agent"
	DialTimeoutSec int    `json:"dial_timeout_sec"` // Thời gian chờ kết nối (giây)
	MaxConns       int    `json:"max_conns"`        // Giới hạn bảo vệ kết nối đồng thời; 0 = không giới hạn
}

func defaultConfig() Config {
	return Config{
		Mode:           "relay",
		ListenHost:     "0.0.0.0",
		ListenPort:     "2022",
		LocalTarget:    "127.0.0.1:2022",
		DialTimeoutSec: 10,
		MaxConns:       0,
	}
}

func randomToken() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("t-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func loadConfig(configPath string) Config {
	cfg := defaultConfig()

	if data, err := os.ReadFile(configPath); err == nil {
		if err := json.Unmarshal(data, &cfg); err != nil {
			log.Fatalf("Lỗi đọc tệp cấu hình %s: %v", configPath, err)
		}
	} else if os.IsNotExist(err) && firstEnv("MODE", "PROXY_MODE") == "" && os.Getenv("TARGET_ADDR") == "" {
		cfg.TunnelToken = randomToken()
		if raw, mErr := json.MarshalIndent(cfg, "", "  "); mErr == nil {
			_ = os.WriteFile(configPath, append(raw, '\n'), 0o600)
		}
	}

	if v := firstEnv("MODE", "PROXY_MODE"); v != "" {
		cfg.Mode = v
	}
	if v := os.Getenv("LISTEN_HOST"); v != "" {
		cfg.ListenHost = v
	}
	if v := firstEnv("LISTEN_PORT", "SERVER_PORT", "PORT"); v != "" {
		cfg.ListenPort = v
	}
	if v := os.Getenv("TARGET_ADDR"); v != "" {
		cfg.TargetAddr = v
	}
	if v := os.Getenv("RELAY_ADDR"); v != "" {
		cfg.RelayAddr = v
	}
	if v := os.Getenv("LOCAL_TARGET"); v != "" {
		cfg.LocalTarget = v
	}
	if v := os.Getenv("TUNNEL_TOKEN"); v != "" {
		cfg.TunnelToken = v
	}
	if v := os.Getenv("DIAL_TIMEOUT_SEC"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.DialTimeoutSec = n
		}
	}
	if v := os.Getenv("MAX_CONNS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.MaxConns = n
		}
	}

	if cfg.DialTimeoutSec <= 0 {
		cfg.DialTimeoutSec = 10
	}
	if cfg.MaxConns < 0 {
		cfg.MaxConns = 0
	}
	if cfg.ListenHost == "" {
		cfg.ListenHost = "0.0.0.0"
	}
	if cfg.ListenPort == "" {
		cfg.ListenPort = "2022"
	}
	if cfg.LocalTarget == "" {
		cfg.LocalTarget = "127.0.0.1:2022"
	}

	cfg.Mode = strings.ToLower(strings.TrimSpace(cfg.Mode))
	return cfg
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func main() {
	log.SetFlags(log.LstdFlags | log.Lmsgprefix)
	log.SetPrefix("[go-proxy] ")

	configPath := flag.String("config", "config.json", "Đường dẫn tệp config.json")
	flagMode := flag.String("mode", "", "Chế độ: relay, agent hoặc proxy")
	flagListen := flag.String("listen", "", "Địa chỉ lắng nghe host:port")
	flagTarget := flag.String("target", "", "Địa chỉ SFTP đích host:port (chế độ proxy)")
	flagRelay := flag.String("relay", "", "Địa chỉ máy chủ relay host:port (chế độ agent)")
	flagLocal := flag.String("local", "", "Địa chỉ SFTP nội bộ host:port (chế độ agent)")
	flagToken := flag.String("token", "", "Mã xác thực tunnel")
	flag.Parse()

	cfg := loadConfig(*configPath)
	if *flagMode != "" {
		cfg.Mode = strings.ToLower(strings.TrimSpace(*flagMode))
	}
	if *flagListen != "" {
		h, p, err := net.SplitHostPort(*flagListen)
		if err != nil {
			log.Fatalf("Địa chỉ -listen không hợp lệ %q: %v", *flagListen, err)
		}
		cfg.ListenHost = h
		cfg.ListenPort = p
	}
	if *flagTarget != "" {
		cfg.TargetAddr = *flagTarget
	}
	if *flagRelay != "" {
		cfg.RelayAddr = *flagRelay
	}
	if *flagLocal != "" {
		cfg.LocalTarget = *flagLocal
	}
	if *flagToken != "" {
		cfg.TunnelToken = *flagToken
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	switch cfg.Mode {
	case "proxy":
		if cfg.TargetAddr == "" {
			log.Fatal("Chế độ proxy yêu cầu TARGET_ADDR (hoặc target_addr trong config.json)")
		}
		runDirectProxy(ctx, cfg)
	case "relay":
		if cfg.TunnelToken == "" {
			cfg.TunnelToken = randomToken()
		}
		runRelayServer(ctx, cfg)
	case "agent":
		if cfg.RelayAddr == "" {
			log.Fatal("Chế độ agent yêu cầu RELAY_ADDR (hoặc tham số -relay)")
		}
		if cfg.TunnelToken == "" {
			log.Fatal("Chế độ agent yêu cầu TUNNEL_TOKEN (hoặc tham số -token)")
		}
		runAgent(ctx, cfg)
	default:
		log.Fatalf("Chế độ không hợp lệ %q (chỉ hỗ trợ: relay, agent, proxy)", cfg.Mode)
	}
}

// ============================================================================
// Chế độ 1: Proxy TCP/SFTP trực tiếp
// ============================================================================

func runDirectProxy(ctx context.Context, cfg Config) {
	listenAddr := net.JoinHostPort(cfg.ListenHost, cfg.ListenPort)
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		log.Fatalf("Không thể mở cổng %s: %v", listenAddr, err)
	}
	defer ln.Close()

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	printStartupBanner("proxy", listenAddr, cfg.ListenPort, cfg.TargetAddr, "")
	log.Println("Altare Go application ready")

	var sem chan struct{}
	if cfg.MaxConns > 0 {
		sem = make(chan struct{}, cfg.MaxConns)
	}
	dialTimeout := time.Duration(cfg.DialTimeoutSec) * time.Second

	for {
		clientConn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}

		if sem != nil {
			select {
			case sem <- struct{}{}:
			default:
				_ = clientConn.Close()
				continue
			}
		}

		go func(c net.Conn) {
			if sem != nil {
				defer func() { <-sem }()
			}
			handleDirectConn(ctx, c, cfg.TargetAddr, dialTimeout)
		}(clientConn)
	}
}

func handleDirectConn(ctx context.Context, clientConn net.Conn, targetAddr string, dialTimeout time.Duration) {
	setTCPKeepAlive(clientConn)

	dialer := net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}
	upstreamConn, err := dialer.DialContext(ctx, "tcp", targetAddr)
	if err != nil {
		_ = clientConn.Close()
		return
	}
	setTCPKeepAlive(upstreamConn)

	pipeBidirectional(clientConn, upstreamConn, nil)
}

// ============================================================================
// Chế độ 2: Máy chủ Relay thụ động (chỉ đợi server SFTP gốc kết nối và giữ phiên)
// ============================================================================

type relayState struct {
	token       string
	dialTimeout time.Duration

	ctrlMu   sync.Mutex
	ctrlConn net.Conn

	pendingMu sync.Mutex
	pending   map[string]chan net.Conn

	reqSeq atomic.Uint64
}

func runRelayServer(ctx context.Context, cfg Config) {
	listenAddr := net.JoinHostPort(cfg.ListenHost, cfg.ListenPort)
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		log.Fatalf("Không thể mở cổng %s: %v", listenAddr, err)
	}
	defer ln.Close()

	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()

	state := &relayState{
		token:       cfg.TunnelToken,
		dialTimeout: time.Duration(cfg.DialTimeoutSec) * time.Second,
		pending:     make(map[string]chan net.Conn),
	}

	printStartupBanner("relay", listenAddr, cfg.ListenPort, "", cfg.TunnelToken)
	log.Println("Altare Go application ready")

	var sem chan struct{}
	if cfg.MaxConns > 0 {
		sem = make(chan struct{}, cfg.MaxConns)
	}
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			continue
		}

		go state.handleIncoming(ctx, conn, sem)
	}
}

func (s *relayState) handleIncoming(ctx context.Context, conn net.Conn, sem chan struct{}) {
	setTCPKeepAlive(conn)

	// Đọc 1 byte đầu nhanh (40ms): chỉ chờ đọc đủ 14 byte nếu bắt đầu bằng 'G' (GO-PROXY-...).
	// Khách SFTP thường chờ banner SSH hoặc gửi "SSH-...", nên không bị khựng 200ms.
	prefixBuf := make([]byte, len(ctrlPrefix))
	_ = conn.SetReadDeadline(time.Now().Add(40 * time.Millisecond))
	n1, err := conn.Read(prefixBuf[:1])
	var n int
	if n1 == 1 {
		n = 1
		if prefixBuf[0] == 'G' {
			_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
			nRest, errRest := io.ReadFull(conn, prefixBuf[1:])
			n += nRest
			err = errRest
		}
	}
	_ = conn.SetReadDeadline(time.Time{})

	if err != nil && n == 0 {
		var ne net.Error
		if !(errors.As(err, &ne) && ne.Timeout()) && !errors.Is(err, io.ErrUnexpectedEOF) {
			_ = conn.Close()
			return
		}
	}

	preRead := prefixBuf[:n]
	if bytes.Equal(preRead, []byte(ctrlPrefix)) {
		s.handleCtrlConn(ctx, conn)
		return
	}
	if bytes.Equal(preRead, []byte(dataPrefix)) {
		s.handleDataConn(conn)
		return
	}

	// Người dùng SFTP kết nối để truyền tải tệp.
	if sem != nil {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		default:
			_ = conn.Close()
			return
		}
	}

	s.handleSFTPClient(ctx, conn, preRead)
}

func (s *relayState) handleCtrlConn(ctx context.Context, conn net.Conn) {
	line, err := readLine(conn, 512, 5*time.Second)
	if err != nil {
		_ = conn.Close()
		return
	}

	if !tokensEqual(line, s.token) {
		_, _ = conn.Write([]byte("ERR unauthorized\n"))
		_ = conn.Close()
		return
	}

	// Giữ độc quyền kết nối proxy hiện tại: nếu đã có máy chủ gốc đang giữ kết nối, từ chối bên khác chen vào.
	s.ctrlMu.Lock()
	if s.ctrlConn != nil {
		s.ctrlMu.Unlock()
		_, _ = conn.Write([]byte("ERR busy\n"))
		_ = conn.Close()
		return
	}
	if _, err := conn.Write([]byte("OK\n")); err != nil {
		s.ctrlMu.Unlock()
		_ = conn.Close()
		return
	}
	s.ctrlConn = conn
	s.ctrlMu.Unlock()

	defer func() {
		s.ctrlMu.Lock()
		if s.ctrlConn == conn {
			s.ctrlConn = nil
		}
		s.ctrlMu.Unlock()
		_ = conn.Close()
	}()

	for {
		if ctx.Err() != nil {
			return
		}
		msg, err := readLine(conn, 256, 60*time.Second)
		if err != nil {
			return
		}
		if msg == "PING" {
			s.ctrlMu.Lock()
			active := s.ctrlConn == conn
			if active {
				_, wErr := conn.Write([]byte("PONG\n"))
				if wErr != nil {
					s.ctrlMu.Unlock()
					return
				}
			}
			s.ctrlMu.Unlock()
		}
	}
}

func (s *relayState) handleDataConn(conn net.Conn) {
	line, err := readLine(conn, 512, 5*time.Second)
	if err != nil {
		_ = conn.Close()
		return
	}

	parts := strings.Fields(line)
	if len(parts) != 2 || !tokensEqual(parts[0], s.token) {
		_ = conn.Close()
		return
	}
	reqID := parts[1]

	s.pendingMu.Lock()
	ch, ok := s.pending[reqID]
	if ok {
		delete(s.pending, reqID)
	}
	s.pendingMu.Unlock()

	if !ok {
		_ = conn.Close()
		return
	}

	if _, err := conn.Write([]byte("GO\n")); err != nil {
		_ = conn.Close()
		close(ch)
		return
	}

	ch <- conn
}

func (s *relayState) handleSFTPClient(ctx context.Context, clientConn net.Conn, preRead []byte) {
	idNum := s.reqSeq.Add(1)
	reqID := strconv.FormatUint(idNum, 10)

	ch := make(chan net.Conn, 1)
	s.pendingMu.Lock()
	s.pending[reqID] = ch
	s.pendingMu.Unlock()

	defer func() {
		s.pendingMu.Lock()
		delete(s.pending, reqID)
		s.pendingMu.Unlock()
	}()

	s.ctrlMu.Lock()
	ctrl := s.ctrlConn
	var err error
	if ctrl == nil {
		err = errors.New("chưa có máy chủ SFTP gốc kết nối")
	} else {
		_, err = fmt.Fprintf(ctrl, "OPEN %s\n", reqID)
	}
	s.ctrlMu.Unlock()

	if err != nil {
		_ = clientConn.Close()
		return
	}

	timer := time.NewTimer(s.dialTimeout)
	defer timer.Stop()

	var dataConn net.Conn
	select {
	case dataConn = <-ch:
		if dataConn == nil {
			_ = clientConn.Close()
			return
		}
	case <-timer.C:
		_ = clientConn.Close()
		return
	case <-ctx.Done():
		_ = clientConn.Close()
		return
	}

	pipeBidirectional(clientConn, dataConn, preRead)
}

// ============================================================================
// Chế độ 3: Agent (chạy trên máy chứa server-bakup-sftp, chủ động giữ kết nối tới relay)
// ============================================================================

func runAgent(ctx context.Context, cfg Config) {
	log.Printf("Đang khởi chạy agent: relay=%s -> local=%s", cfg.RelayAddr, cfg.LocalTarget)
	dialTimeout := time.Duration(cfg.DialTimeoutSec) * time.Second
	backoff := time.Second

	for {
		if ctx.Err() != nil {
			return
		}

		err := runAgentSession(ctx, cfg.RelayAddr, cfg.LocalTarget, cfg.TunnelToken, dialTimeout)
		if ctx.Err() != nil {
			return
		}
		log.Printf("Mất kết nối tới relay (%v), thử lại sau %s...", err, backoff)

		select {
		case <-time.After(backoff):
		case <-ctx.Done():
			return
		}
		if backoff < 10*time.Second {
			backoff *= 2
			if backoff > 10*time.Second {
				backoff = 10 * time.Second
			}
		}
	}
}

func runAgentSession(ctx context.Context, relayAddr, localTarget, token string, dialTimeout time.Duration) error {
	dialer := net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}
	ctrlConn, err := dialer.DialContext(ctx, "tcp", relayAddr)
	if err != nil {
		return err
	}
	defer ctrlConn.Close()
	setTCPKeepAlive(ctrlConn)

	if _, err := fmt.Fprintf(ctrlConn, "%s%s\n", ctrlPrefix, token); err != nil {
		return err
	}

	ack, err := readLine(ctrlConn, 256, 5*time.Second)
	if err != nil {
		return fmt.Errorf("không đọc được phản hồi xác thực: %w", err)
	}
	if ack != "OK" {
		return fmt.Errorf("relay từ chối kết nối: %s", ack)
	}

	log.Printf("Đã kết nối và giữ phiên tới relay %s -> %s", relayAddr, localTarget)

	sessionCtx, cancelSession := context.WithCancel(ctx)
	defer cancelSession()

	var writeMu sync.Mutex
	go func() {
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				writeMu.Lock()
				_, err := ctrlConn.Write([]byte("PING\n"))
				writeMu.Unlock()
				if err != nil {
					return
				}
			case <-sessionCtx.Done():
				return
			}
		}
	}()

	for {
		line, err := readLine(ctrlConn, 256, 60*time.Second)
		if err != nil {
			return err
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "PONG":
			continue
		case "OPEN":
			if len(fields) >= 2 {
				reqID := fields[1]
				go handleAgentOpen(ctx, relayAddr, localTarget, token, reqID, dialTimeout)
			}
		}
	}
}

func handleAgentOpen(ctx context.Context, relayAddr, localTarget, token, reqID string, dialTimeout time.Duration) {
	dialer := net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}
	dataConn, err := dialer.DialContext(ctx, "tcp", relayAddr)
	if err != nil {
		return
	}
	setTCPKeepAlive(dataConn)

	if _, err := fmt.Fprintf(dataConn, "%s%s %s\n", dataPrefix, token, reqID); err != nil {
		_ = dataConn.Close()
		return
	}

	goLine, err := readLine(dataConn, 64, dialTimeout)
	if err != nil || goLine != "GO" {
		_ = dataConn.Close()
		return
	}

	localConn, err := dialer.DialContext(ctx, "tcp", localTarget)
	if err != nil {
		_ = dataConn.Close()
		return
	}
	setTCPKeepAlive(localConn)

	pipeBidirectional(dataConn, localConn, nil)
}

// ============================================================================
// Tiện ích dùng chung
// ============================================================================

var copyBufPool = sync.Pool{
	New: func() any {
		b := make([]byte, 1024*1024)
		return &b
	},
}

func detectPublicIP() string {
	for _, k := range []string{"PUBLIC_IP", "SERVER_IP"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" && v != "0.0.0.0" && v != "::" {
			return v
		}
	}

	client := &http.Client{Timeout: 2 * time.Second}
	endpoints := []string{
		"https://api.ipify.org",
		"https://checkip.amazonaws.com",
		"https://ifconfig.me/ip",
	}
	for _, url := range endpoints {
		resp, err := client.Get(url)
		if err != nil {
			continue
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 64))
		_ = resp.Body.Close()
		if err == nil && resp.StatusCode == http.StatusOK {
			ip := strings.TrimSpace(string(body))
			if net.ParseIP(ip) != nil {
				return ip
			}
		}
	}
	return "<IP_CONG_KHAI>"
}

func printStartupBanner(mode, listenAddr, port, targetAddr, token string) {
	// Xóa toàn bộ log cũ trên màn hình console trước khi hiển thị thông tin máy chủ.
	fmt.Print("\033[H\033[2J")
	publicIP := detectPublicIP()
	publicAddr := net.JoinHostPort(publicIP, port)

	modeLabel := mode
	if mode == "relay" {
		modeLabel = "relay (chờ máy chủ SFTP gốc kết nối)"
	} else if mode == "proxy" {
		modeLabel = "proxy (chuyển tiếp trực tiếp)"
	}

	fmt.Println("============================================================")
	fmt.Printf("  go-proxy | Chế độ: %s\n", modeLabel)
	fmt.Printf("  Địa chỉ công khai : %s\n", publicAddr)
	fmt.Printf("  Cổng lắng nghe    : %s\n", listenAddr)
	if targetAddr != "" {
		fmt.Printf("  Máy chủ đích      : %s\n", targetAddr)
	}
	if token != "" {
		fmt.Printf("  Mã xác thực       : %s\n", token)
	}
	fmt.Println("------------------------------------------------------------")
}

func readLine(conn net.Conn, maxBytes int, timeout time.Duration) (string, error) {
	_ = conn.SetReadDeadline(time.Now().Add(timeout))
	defer conn.SetReadDeadline(time.Time{})

	buf := make([]byte, 0, 64)
	one := make([]byte, 1)
	for len(buf) < maxBytes {
		n, err := conn.Read(one)
		if n > 0 {
			if one[0] == '\n' {
				return strings.TrimSpace(string(buf)), nil
			}
			buf = append(buf, one[0])
		}
		if err != nil {
			return "", err
		}
	}
	return "", errors.New("dòng dữ liệu bắt tay quá dài")
}

func setTCPKeepAlive(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.SetNoDelay(true)
		_ = tc.SetKeepAlive(true)
		_ = tc.SetKeepAlivePeriod(30 * time.Second)
		_ = tc.SetReadBuffer(16 * 1024 * 1024)
		_ = tc.SetWriteBuffer(16 * 1024 * 1024)
	}
}

func tokensEqual(a, b string) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func pipeBidirectional(clientConn, upstreamConn net.Conn, preRead []byte) {
	defer clientConn.Close()
	defer upstreamConn.Close()

	var wg sync.WaitGroup
	wg.Add(2)

	// Luồng từ client -> upstream
	go func() {
		defer wg.Done()
		if len(preRead) > 0 {
			if _, err := upstreamConn.Write(preRead); err != nil {
				closeWrite(upstreamConn)
				return
			}
		}
		bufPtr := copyBufPool.Get().(*[]byte)
		_, _ = io.CopyBuffer(upstreamConn, clientConn, *bufPtr)
		copyBufPool.Put(bufPtr)
		closeWrite(upstreamConn)
	}()

	// Luồng từ upstream -> client
	go func() {
		defer wg.Done()
		bufPtr := copyBufPool.Get().(*[]byte)
		_, _ = io.CopyBuffer(clientConn, upstreamConn, *bufPtr)
		copyBufPool.Put(bufPtr)
		closeWrite(clientConn)
	}()

	wg.Wait()
}

func closeWrite(c net.Conn) {
	if tc, ok := c.(*net.TCPConn); ok {
		_ = tc.CloseWrite()
	} else {
		_ = c.Close()
	}
}
