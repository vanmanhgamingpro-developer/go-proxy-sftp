@echo off
setlocal

REM Dien thong tin server altttare cua ban vao day:
if "%RELAY_ADDR%"=="" set RELAY_ADDR=IP_ALTTTARE:PORT_ALTTTARE
if "%LOCAL_TARGET%"=="" set LOCAL_TARGET=127.0.0.1:2022
if "%TUNNEL_TOKEN%"=="" set TUNNEL_TOKEN=change-this-secret-token

go run main.go -mode=agent -relay=%RELAY_ADDR% -local=%LOCAL_TARGET% -token=%TUNNEL_TOKEN%
pause
