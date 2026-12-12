@echo off
setlocal

echo [Shape Sidecar] Installing dependencies...
cd /d "%~dp0"
call npm install --omit=dev --no-audit 2>&1
if errorlevel 1 (echo [Shape Sidecar] npm install failed & exit /b 1)

echo [Shape Sidecar] Packaging executable...
call npx pkg shape_svc.js ^
  --target node18-win-x64 ^
  --no-bytecode ^
  --public ^
  --public-packages "*" ^
  --output ..\..\eclipse_rt.exe 2>&1
if errorlevel 1 (echo [Shape Sidecar] pkg failed & exit /b 1)

echo [Shape Sidecar] Done. eclipse_rt.exe placed beside eclipse.exe build output.
endlocal
