@echo off
chcp 65001 > nul
cd /d "%~dp0"
title WB ПВЗ - Настройка автозагрузки
echo ==============================================================
echo    Включение автозагрузки Агента WB ПВЗ при старте Windows
echo ==============================================================
echo.

powershell -NoProfile -Command "$ws = New-Object -ComObject WScript.Shell; $s = $ws.CreateShortcut([System.IO.Path]::Combine($env:APPDATA, 'Microsoft\Windows\Start Menu\Programs\Startup\WB_Stickers.lnk')); $s.TargetPath = [System.IO.Path]::Combine((Get-Location).Path, 'Запустить_Агента.bat'); $s.WorkingDirectory = (Get-Location).Path; $s.IconLocation = [System.IO.Path]::Combine((Get-Location).Path, 'wb_stickers.exe'); $s.Save()"

if exist "%APPDATA%\Microsoft\Windows\Start Menu\Programs\Startup\WB_Stickers.lnk" (
    echo [УСПЕХ] Агент добавлен в автозагрузку Windows!
    echo Теперь при каждом включении компьютера агент будет запускаться автоматически.
) else (
    echo [ОШИБКА] Не удалось создать ярлык в автозагрузке.
)
echo.
pause
