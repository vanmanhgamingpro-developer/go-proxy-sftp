# go-proxy (SFTP Proxy / Reverse Tunnel cho Go 1.25)

Server proxy viết hoàn toàn bằng Go standard library (không cần tải thư viện ngoài), dùng để chuyển tiếp kết nối SFTP tới web mẹ (`server-bakup-sftp`, cổng SFTP mặc định `2022`) thông qua container Go 1.25 trên `altttare`.

## Cấu trúc file
- `go.mod`: Khai báo module Go 1.25 (zero dependencies).
- `main.go`: Mã nguồn chính hỗ trợ 3 chế độ: `proxy`, `relay`, `agent`.
- `config.example.json`: File cấu hình mẫu (có thể copy thành `config.json` hoặc cấu hình qua biến môi trường).

---

## Cách chạy trên `altttare` (`SFTP-vanmanhgaming`)

1. Upload `go.mod`, `main.go` (và `config.json` nếu dùng) lên thư mục gốc server trên `altttare`.
2. Trong tab **Startup**:
   - **Docker image**: `Go 1.25`
   - **Startup command**: `go run {{GO_ENTRY}}`
   - **GO_ENTRY**: `main.go` (hoặc `.`)
3. Server tự động đọc biến môi trường `SERVER_PORT` do `altttare` cấp làm cổng lắng nghe (`0.0.0.0:$SERVER_PORT`).

---

## Chọn chế độ phù hợp

### Cách 1: `proxy` (Web mẹ đã có IP/Domain + Port công khai)
Dùng khi `server-bakup-sftp` đã mở port (VPS, port-forward, hoặc openport).

Cấu hình bằng biến môi trường hoặc `config.json`:
```json
{
  "mode": "proxy",
  "listen_host": "0.0.0.0",
  "target_addr": "IP_HOAC_DOMAIN_WEB_ME:2022",
  "dial_timeout_sec": 10,
  "max_conns": 100
}
```
Hoặc dùng biến môi trường:
- `MODE=proxy`
- `TARGET_ADDR=IP_HOAC_DOMAIN_WEB_ME:2022`

### Cách 2: `relay` + `agent` (Web mẹ chạy local/NAT, không có port công khai)
Dùng `altttare` làm điểm nhận SFTP công khai, còn máy chạy `server-bakup-sftp` chủ động kết nối ngược ra `altttare` qua **cùng 1 cổng duy nhất** (`SERVER_PORT`).

1. **Trên `altttare`** (`config.json` hoặc biến môi trường):
   ```json
   {
     "mode": "relay",
     "listen_host": "0.0.0.0",
     "tunnel_token": "dat-mat-khau-bi-mat-o-day",
     "dial_timeout_sec": 10,
     "max_conns": 100
   }
   ```
   (Hoặc env: `MODE=relay`, `TUNNEL_TOKEN=dat-mat-khau-bi-mat-o-day`)

2. **Trên máy chạy `server-bakup-sftp`**:
   ```bash
   go run main.go -mode=agent -relay=IP_ALTTTARE:PORT_ALTTTARE -local=127.0.0.1:2022 -token=dat-mat-khau-bi-mat-o-day
   ```
3. **Kết nối SFTP** (WinSCP / FileZilla / `sftp`):
   - Host: `IP_ALTTTARE`
   - Port: `PORT_ALTTTARE`
   - Username / Password: tài khoản SFTP cấu hình trong `server-bakup-sftp/config.yml` (hoặc `users.yml`).
