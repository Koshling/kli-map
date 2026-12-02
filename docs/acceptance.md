# Приёмка KLI-Map

Соберите кандидат в новой папке. Проверьте SHA по PR. Команда запуска указывает на только что собранный файл.

При локальной передаче можно сразу открыть папку рабочего checkout и начать с `git rev-parse HEAD`.

## Windows PowerShell

~~~powershell
git clone --branch final-v1-polish https://github.com/Koshling/kli-map.git kli-map-rc
Set-Location kli-map-rc
git rev-parse HEAD
go version
gofmt -l cmd internal
go test ./...
go vet ./...
go build -trimpath -o .\kli-map-rc.exe ./cmd/kli-map
.\kli-map-rc.exe --demo --seed=42
.\kli-map-rc.exe
~~~

## Fedora

~~~sh
git clone --branch final-v1-polish https://github.com/Koshling/kli-map.git kli-map-rc
cd kli-map-rc
git rev-parse HEAD
go version
gofmt -l cmd internal
go test ./...
go test -race ./...
go vet ./...
go build -trimpath -o ./kli-map-rc ./cmd/kli-map
./kli-map-rc --demo --seed=42
./kli-map-rc
~~~

## Что проверить в терминале

1. Сравните мир и континент при seed 7, 42 и 99. Попробуйте Grow и запуск с `--geometry=voronoi`. Проверьте характер границ разных томов, читаемость заливок и сохранение берега при смене графики.
2. В демо наведитесь на Archives. ЛКМ открывает каталог, Backspace возвращает наверх, ПКМ показывает данные. На воде ПКМ открывает легенду. Для совмещённых маркеров используйте Tab и Enter. Откройте Empty, закройте окно, проверьте возврат.
3. Переключите S трижды, A дважды. Измените размер окна от 80×24 до 240×66 и обратно. Проверьте подписи, выбор курсором, светлый фон с `--light`, монохром с `--no-color`, переходы и фон воды.
4. В реальном режиме сверяйте выбранные имена и размеры с тестовым каталогом. В ограниченном снимке введите часть имени после / и нажмите Tab. Убедитесь, что Enter открывает пропущенную директорию. Попробуйте Esc во время поиска или обследования.
5. Нажмите R внутри каталога, вернитесь к миру до окончания обхода. Удалите или переименуйте только свой временный тестовый каталог, затем обновите. Повторите с `--refresh=30s`. Проверьте границы, выбор, время последнего обследования и работоспособность после отмены.
6. Проверьте появление и штатное извлечение съёмного накопителя при открытой карте и панели. На Fedora с Btrfs проверьте список точек монтирования. Обход выбирает один корень тома и может не охватить соседние подтома.
7. Измените seed через G в демо. В реальном режиме G и Enter сохраняют seed в профиле. Проверьте повторный запуск и приоритет явного `--seed`.
8. Завершите по Q и Ctrl+C из карты, панели и во время обхода. В исходной оболочке проверьте ввод, курсор, цвета и поведение мыши. Для отчёта достаточно ОС, терминала, seed и шагов на синтетических данных.
9. Запустите атлас повторно после обследования. Проверьте появление стран с пометкой `cached`, вход в континент во время обновления и исчезновение пометки после свежего обхода. Сравните с `--no-cache`. Сведения о расположении файлов и удалении кэша есть в README.
10. Временно переименуйте собственную тестовую директорию между запусками. При следующем запуске убедитесь, что её старое имя исчезло, другие сохранённые территории показаны с пометкой `cached`, а свободное место совпадает с текущими сведениями тома.

## Замеры на реальных томах в Windows

Запустите блок из каталога исходников. Он соберёт бинарник и использует отдельный пустой каталог кэша. Для каждой отметки вернитесь в окно PowerShell и нажмите Enter сразу после события. Замеры времени включают реакцию и переключение между окнами. Во время записи CPU оставьте атлас в покое.

~~~powershell
$folder = Join-Path ([IO.Path]::GetTempPath()) ('kli-map-rc-' + [guid]::NewGuid())
New-Item -ItemType Directory -Path $folder | Out-Null
$exe = Join-Path $folder 'kli-map.exe'
go build -trimpath -o $exe ./cmd/kli-map
if ($LASTEXITCODE) { throw 'Сборка не удалась' }
$originalLocalAppData = $env:LOCALAPPDATA
try {
    $env:LOCALAPPDATA = $folder
    foreach ($run in 'logical:cold','logical:warm','logical:off','allocated:cold','allocated:warm') {
        $mode, $kind = $run.Split(':')
        $flags = @("--size=$mode", '--seed=42', '--no-animation')
        if ($kind -eq 'off') { $flags += '--no-cache' }
        Write-Host "`n$run"
        $clock = [Diagnostics.Stopwatch]::StartNew()
        $process = Start-Process -FilePath $exe -ArgumentList $flags -PassThru
        foreach ($mark in 'первый кадр','первые страны','свежий обход завершён') {
            $null = Read-Host $mark
            Write-Host "$mark $($clock.ElapsedMilliseconds) мс"
        }
        $process.Refresh()
        $ram = $process.WorkingSet64
        $cpu = $process.TotalProcessorTime.TotalMilliseconds
        Start-Sleep -Seconds 5
        $process.Refresh()
        [pscustomobject]@{
            IdleCpuMsOver5s = $process.TotalProcessorTime.TotalMilliseconds - $cpu
            AfterSurveyBytes = $ram
            PeakWorkingSetBytes = $process.PeakWorkingSet64
            BinaryBytes = (Get-Item -LiteralPath $exe).Length
        } | Format-List
        $null = Read-Host 'Несколько раз откройте одну крупную директорию, вернитесь к миру и нажмите R. После обхода нажмите Enter'
        $process.Refresh()
        Write-Host "WorkingSetBytes $($process.WorkingSet64)"
        $null = Read-Host 'В атласе нажмите Q, затем вернитесь сюда и нажмите Enter'
        if (!$process.WaitForExit(2000)) { throw 'Завершите атлас перед следующим прогоном' }
        $file = Join-Path $folder "kli-map\survey-$mode.jsonl"
        if (Test-Path -LiteralPath $file) {
            Write-Host "CacheBytes $((Get-Item -LiteralPath $file).Length)"
        }
    }
} finally {
    $env:LOCALAPPDATA = $originalLocalAppData
}
~~~

На первых двух входах в одну директорию можно отдельно засечь время от Enter до появления карты и окончания обследования. Во время обхода строка состояния показывает счётчик `visited` для текущего задания. Он может отставать от итогового числа. Для отчёта достаточно чисел и признака `cached` при первом появлении стран. Удалите созданный временный каталог после замеров, если сохранённые оценки больше не нужны.

## Сборки из одного checkout

В PowerShell запустите в отдельной сессии из каталога исходников.

~~~powershell
$env:CGO_ENABLED = "0"
foreach ($target in "windows/amd64", "linux/amd64", "linux/arm64") {
    $env:GOOS, $env:GOARCH = $target.Split("/")
    $name = "kli-map-$env:GOOS-$env:GOARCH"
    if ($env:GOOS -eq "windows") { $name += ".exe" }
    go build -trimpath -o $name ./cmd/kli-map
    if ($LASTEXITCODE) { break }
}
~~~

~~~sh
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -o kli-map-windows-amd64.exe ./cmd/kli-map
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o kli-map-linux-amd64 ./cmd/kli-map
CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o kli-map-linux-arm64 ./cmd/kli-map
~~~

Флаг `-trimpath` убирает локальные пути сборки. Таблицы символов и отладочная информация остаются в бинарнике.
