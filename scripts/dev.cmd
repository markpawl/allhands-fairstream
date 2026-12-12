@echo off
rem Runs the three services with the bundled PowerShell script, bypassing the
rem execution policy for this one invocation only.
powershell -NoProfile -ExecutionPolicy Bypass -File "%~dp0dev.ps1" %*
