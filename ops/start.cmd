@echo off
rem Starts everything on this computer for testing. Needs Go and PostgreSQL.
cd /d "%~dp0"
go run . up %*
exit /b %errorlevel%
