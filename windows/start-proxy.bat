@echo off
setlocal
cd /d "%~dp0"
if not exist "data\dir-vps.key.pub" (
  echo Missing data\dir-vps.key.pub. Re-extract the complete BNW package.
  pause
  exit /b 1
)
echo Starting BNW SOCKS5 proxy on 127.0.0.1:5165
echo Keep this window open. Press Ctrl+C to stop the proxy.
bnw.exe proxy -config bnwrc-vps
pause
