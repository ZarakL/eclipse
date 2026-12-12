@echo off
REM Eclipse Server Startup Script
REM Loads .env file and starts the server

echo.
echo ======================================
echo   Eclipse Server Startup Script
echo ======================================
echo.

REM Check if .env file exists
if not exist ".env" (
    echo [ERROR] .env file not found!
    echo Please create a .env file with WHOP_API_KEY
    pause
    exit /b 1
)

REM Load .env file
echo Loading .env file...
for /f "usebackq tokens=1,* delims==" %%a in (".env") do (
    set "line=%%a"
    REM Skip comments and empty lines
    if not "!line:~0,1!"=="#" if not "!line!"=="" (
        set "%%a=%%b"
        echo   - Loaded %%a
    )
)

echo.
echo Starting Eclipse Server...
echo.

REM Start the server
eclipse-server.exe
