@echo off
setlocal
set "output=%~1"
if not defined output set "output=dvsplit.exe"

go -C "%~dp0." build -trimpath -ldflags "-s -w" -o "%output%" ./cmd/dvsplit
exit /b %errorlevel%
