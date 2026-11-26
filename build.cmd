@echo off
setlocal
set "output=%~1"
if not defined output set "output=dvsplit.exe"
set "guiOutput=%~2"
if not defined guiOutput set "guiOutput=dvsplit-gui.exe"
set "CGO_ENABLED=0"

go -C "%~dp0." build -trimpath -ldflags "-s -w" -o "%output%" ./cmd/dvsplit
if errorlevel 1 exit /b %errorlevel%
go -C "%~dp0." build -trimpath -ldflags "-s -w -H=windowsgui" -o "%guiOutput%" ./cmd/dvsplit-gui
exit /b %errorlevel%
