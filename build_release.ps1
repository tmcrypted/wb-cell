$ErrorActionPreference = "Stop"

$Version = "2.0.0"
$DistDir = Join-Path $PSScriptRoot "dist"
$StageDir = Join-Path $DistDir "WB_Stickers_v$Version"
$ExePath = Join-Path $StageDir "WB_Stickers.exe"
$ZipPath = Join-Path $DistDir "WB_Stickers_Windows_x64.zip"

Write-Host "==================================================" -ForegroundColor Magenta
Write-Host "  Сборка релиза WB ПВЗ Стикеры v$Version (Win 10/11)" -ForegroundColor Magenta
Write-Host "==================================================" -ForegroundColor Magenta

if (Test-Path $StageDir) { Remove-Item -Recurse -Force $StageDir }
if (Test-Path $ZipPath) { Remove-Item -Force $ZipPath }
New-Item -ItemType Directory -Force -Path $StageDir | Out-Null

Write-Host "[1/3] Компиляция GUI-версии (без консоли, Windows 10/11 x64)..."
$env:GOOS = "windows"
$env:GOARCH = "amd64"
$env:CGO_ENABLED = "0"

go build -trimpath -ldflags="-s -w -H=windowsgui" -o $ExePath ./cmd/agent
if ($LASTEXITCODE -ne 0) {
    throw "Ошибка сборки Go!"
}

Write-Host "[2/3] Создание краткой инструкции для архива..."
$QuickGuide = @"
============================================================
  WB ПВЗ — Агент автопечати стикеров v$Version
  Совместимость: Windows 10 и Windows 11 (64-bit)
============================================================

БЫСТРЫЙ СТАРТ (1 КЛИК):
1. Подключите термопринтер (Xprinter XP-365B или совместимый TSPL) по USB.
2. Запустите файл WB_Stickers.exe.
3. Откроется удобное окно управления (без черной консоли).
   - Выберите ваш термопринтер (обычно находится автоматически).
   - Выберите размер ленты: 58x40 мм или 40x30 мм.
   - Нажмите «Пробная печать» для проверки.
4. Откройте программу «WB ПВЗ» и принимайте товары — стикеры будут
   печататься автоматически!

ФОНОВАЯ РАБОТА И ТРЕЙ:
• При закрытии окна программа НЕ выключается — она продолжает
  работать в системном трее Windows (значок возле часов).
• Чтобы открыть окно снова, кликните по значку в трее.
• Автозагрузка с Windows включается одним переключателем прямо
  внутри интерфейса программы (или через меню трея).
"@
Set-Content -Path (Join-Path $StageDir "БЫСТРЫЙ_СТАРТ.txt") -Value $QuickGuide -Encoding UTF8

Write-Host "[3/3] Упаковка ZIP-архива для GitHub Releases..."
Compress-Archive -Path "$StageDir\*" -DestinationPath $ZipPath -Force

# Также кладем копию exe в корень dist для прямой загрузки на GitHub Releases
Copy-Item $ExePath (Join-Path $DistDir "WB_Stickers.exe") -Force

$SizeMB = [math]::Round((Get-Item $ExePath).Length / 1MB, 2)
Write-Host ""
Write-Host "ГОТОВО!" -ForegroundColor Green
Write-Host "  EXE: $DistDir\WB_Stickers.exe ($SizeMB МБ)"
Write-Host "  ZIP: $ZipPath"
