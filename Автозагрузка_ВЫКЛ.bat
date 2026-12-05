@echo off
chcp 65001 > nul
cd /d "%~dp0"
title WB ПВЗ - Отключение автозагрузки
echo ==============================================================
echo    Отключение автозагрузки Агента WB ПВЗ
echo ==============================================================
echo.

if exist "%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\WB_Stickers.lnk" (
    del /f /q "%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\WB_Stickers.lnk"
    echo [УСПЕХ] Агент удален из автозагрузки Windows.
) else (
    echo [ИНФО] Агент не был установлен в автозагрузку.
)
echo.
pause
